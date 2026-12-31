package identity.auth;

import contracts.events.MemberCreated;
import contracts.events.MemberUpdated;
import contracts.identity.MemberSummary;
import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.member.MemberService;
import identity.outbox.OutboxService;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.mail.MailException;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.TransactionTemplate;

import java.nio.charset.StandardCharsets;
import java.security.SecureRandom;
import java.time.Duration;
import java.time.Instant;
import java.util.ArrayDeque;
import java.util.Deque;
import java.util.HashMap;
import java.util.Locale;
import java.util.Map;
import java.util.UUID;
import java.util.regex.Pattern;

/**
 * Email accounts, proved by a one-time code. A new registration is an inactive member with no
 * password: it cannot sign in and no other service hears of it until the code is verified.
 */
@Service
public class RegistrationService {

    public static class InvalidException extends RuntimeException {
        public InvalidException(String message) { super(message); }
    }

    public static class RuleException extends RuntimeException {
        public RuleException(String message) { super(message); }
    }

    public static class TooManyException extends RuntimeException {
        public TooManyException() { super("too many codes for this address, try again later"); }
    }

    /** One error for every failed verification, so a caller learns nothing about why. */
    public static class InvalidCodeException extends RuntimeException {
        public InvalidCodeException() { super("wrong or expired code"); }
    }

    public static class MailFailedException extends RuntimeException {
        public MailFailedException(Throwable cause) { super("could not send the email", cause); }
    }

    static final int MAX_ATTEMPTS = 5;
    private static final int MAX_PER_HOUR = 5;
    private static final Duration GAP = Duration.ofSeconds(60);
    private static final Duration HOUR = Duration.ofHours(1);
    private static final Pattern EMAIL = Pattern.compile("[^\\s@]+@[^\\s@]+\\.[^\\s@]+");

    private final MemberRepository members;
    private final OtpRepository codes;
    private final PasswordEncoder encoder;
    private final OtpMailer mailer;
    private final OutboxService outbox;
    private final SessionService sessions;
    private final TransactionTemplate tx;
    private final Duration ttl;
    private final SecureRandom random = new SecureRandom();

    // When each address was last sent mail. In memory: there is one Identity instance.
    private final Map<String, Deque<Instant>> sent = new HashMap<>();

    public RegistrationService(MemberRepository members, OtpRepository codes, PasswordEncoder encoder,
                               OtpMailer mailer, OutboxService outbox, SessionService sessions,
                               PlatformTransactionManager transactions,
                               @Value("${otp.ttl-minutes}") long ttlMinutes) {
        this.members = members;
        this.codes = codes;
        this.encoder = encoder;
        this.mailer = mailer;
        this.outbox = outbox;
        this.sessions = sessions;
        this.tx = new TransactionTemplate(transactions);
        this.ttl = Duration.ofMinutes(ttlMinutes);
    }

    /** Returns when the code expires. The answer is the same for an address that has an account. */
    public Instant register(String email, String password, String displayName) {
        String address = checkEmail(email);
        String name = checkName(displayName);
        String passwordHash = encoder.encode(checkPassword(password));
        claimSlot(address);

        String code = newCode();
        String codeHash = encoder.encode(code);
        Instant expiresAt = Instant.now().plus(ttl);
        boolean created = tx.execute(status -> {
            MemberEntity member = members.findByEmail(address).orElse(null);
            if (member != null && !member.isPending()) return false;
            if (member == null) {
                member = members.save(MemberEntity.pending(name, address));
            } else {
                member.rename(name);
            }
            codes.save(new OtpEntity(member.getId(), address, "register", codeHash, passwordHash, expiresAt));
            return true;
        });
        deliver(address, created ? code : null);
        return expiresAt;
    }

    /** Gives a member who has no email login one, once the address is verified. */
    public Instant addEmail(UUID callerId, String email, String password) {
        String address = checkEmail(email);
        String passwordHash = encoder.encode(checkPassword(password));
        tx.executeWithoutResult(status -> requireNoEmailLogin(callerId));
        claimSlot(address);

        String code = newCode();
        String codeHash = encoder.encode(code);
        Instant expiresAt = Instant.now().plus(ttl);
        boolean created = tx.execute(status -> {
            MemberEntity holder = members.findByEmail(address).orElse(null);
            if (holder != null && !holder.isPending() && !holder.getId().equals(callerId)) return false;
            codes.save(new OtpEntity(callerId, address, "add_email", codeHash, passwordHash, expiresAt));
            return true;
        });
        deliver(address, created ? code : null);
        return expiresAt;
    }

    /** The code must come with the password it was asked with, then the caller is signed in. */
    public SessionService.Session verify(String email, String code, String password) {
        String address = email == null ? "" : email.trim().toLowerCase(Locale.ROOT);
        String given = password == null ? "" : password;
        String otp = code == null ? "" : code.trim();
        if (given.getBytes(StandardCharsets.UTF_8).length > 72) throw new InvalidCodeException();

        // A failed try returns null instead of throwing, so that the try is still counted.
        SessionService.Session session = tx.execute(status -> {
            OtpEntity stored = codes.findFirstByEmailAndUsedAtIsNullOrderByCreatedAtDesc(address).orElse(null);
            if (stored == null || codes.countAttempt(stored.getId(), Instant.now(), MAX_ATTEMPTS) != 1) return null;
            if (!encoder.matches(otp, stored.getCodeHash())
                    || stored.getPasswordHash() == null
                    || !encoder.matches(given, stored.getPasswordHash())) return null;
            if (codes.claim(stored.getId(), Instant.now()) != 1) return null;
            MemberEntity member = members.findById(stored.getMemberId()).orElse(null);
            if (member == null) return null;
            boolean applied = "register".equals(stored.getPurpose())
                    ? finishRegistration(member, address, stored.getPasswordHash())
                    : finishAddEmail(member, address, stored.getPasswordHash());
            return applied ? sessions.open(member) : null;
        });
        if (session == null) throw new InvalidCodeException();
        return session;
    }

    private boolean finishRegistration(MemberEntity member, String address, String passwordHash) {
        if (!member.isPending() || !address.equals(member.getEmail())) return false;
        member.verify(passwordHash);
        MemberSummary summary = MemberService.toSummary(member);
        outbox.add("member.created", e -> e.setMemberCreated(MemberCreated.newBuilder().setMember(summary)));
        return true;
    }

    private boolean finishAddEmail(MemberEntity member, String address, String passwordHash) {
        if (!member.isActive() || member.getPasswordHash() != null) return false;
        MemberEntity holder = members.findByEmail(address).orElse(null);
        if (holder != null && !holder.getId().equals(member.getId())) {
            if (!holder.isPending()) return false;
            holder.releaseEmail();          // an unverified registration does not own the address
            members.saveAndFlush(holder);
        }
        member.addEmailLogin(address, passwordHash);
        MemberSummary summary = MemberService.toSummary(member);
        outbox.add("member.updated", e -> e.setMemberUpdated(MemberUpdated.newBuilder().setMember(summary)));
        return true;
    }

    private void requireNoEmailLogin(UUID callerId) {
        MemberEntity member = members.findById(callerId)
                .filter(m -> m.isActive() && "human".equals(m.getKind()))
                .orElseThrow(() -> new RuleException("this account cannot add an email login"));
        if (member.getPasswordHash() != null) throw new RuleException("this account already has an email login");
    }

    /** One mail a minute and five an hour to an address, whether or not it has an account. */
    private synchronized void claimSlot(String address) {
        Instant now = Instant.now();
        sent.values().removeIf(times -> times.peekLast().isBefore(now.minus(HOUR)));
        Deque<Instant> times = sent.computeIfAbsent(address, a -> new ArrayDeque<>());
        while (!times.isEmpty() && times.peekFirst().isBefore(now.minus(HOUR))) times.removeFirst();
        if (times.size() >= MAX_PER_HOUR || (!times.isEmpty() && times.peekLast().isAfter(now.minus(GAP)))) {
            throw new TooManyException();
        }
        times.addLast(now);
    }

    synchronized void forgetSent(String address) {
        sent.remove(address);
    }

    /** A null code means the address already has an account. */
    private void deliver(String address, String code) {
        try {
            if (code == null) mailer.sendAlreadyRegistered(address);
            else mailer.sendCode(address, code, ttl.toMinutes());
        } catch (MailException e) {
            forgetSent(address);            // nothing arrived, so the caller may try again at once
            throw new MailFailedException(e);
        }
    }

    private String newCode() {
        return String.format("%06d", random.nextInt(1_000_000));
    }

    private static String checkEmail(String email) {
        String address = email == null ? "" : email.trim().toLowerCase(Locale.ROOT);
        if (address.length() > 254 || !EMAIL.matcher(address).matches()) {
            throw new InvalidException("a valid email is required");
        }
        return address;
    }

    private static String checkName(String name) {
        String trimmed = name == null ? "" : name.strip();
        if (trimmed.isEmpty() || trimmed.length() > 80 || trimmed.chars().anyMatch(Character::isISOControl)) {
            throw new InvalidException("display_name must be 1 to 80 characters");
        }
        return trimmed;
    }

    private static String checkPassword(String password) {
        // bcrypt reads at most 72 bytes.
        if (password == null || password.length() < 8 || password.getBytes(StandardCharsets.UTF_8).length > 72) {
            throw new InvalidException("password must be 8 to 72 characters");
        }
        return password;
    }
}
