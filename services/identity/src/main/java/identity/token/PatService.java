package identity.token;

import identity.auth.SessionService;
import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.member.MemberService;
import identity.token.PersonalAccessTokenStore.Pat;
import jakarta.persistence.EntityManager;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.security.SecureRandom;
import java.time.Duration;
import java.time.Instant;
import java.util.Base64;
import java.util.List;
import java.util.Set;
import java.util.TreeSet;
import java.util.UUID;

/**
 * Personal access tokens: long-lived secrets for mentors' tools and for agents. Only a hash is
 * stored. A token is exchanged for a short-lived signed token that lists the scopes it may use.
 */
@Service
public class PatService {

    public static final String TOKEN_PREFIX = "forge_pat_";
    /** What a person's token may carry. */
    public static final Set<String> HUMAN_SCOPES = Set.of("tasks:read", "tasks:write", "tasks:approve");
    /** What an agent's token may carry: never tasks:approve, because approval is always a person. */
    public static final Set<String> BOT_SCOPES = Set.of("tasks:read", "tasks:write", "agents:log");

    private static final int MAX_NAME = 100;
    private static final int MAX_DAYS = 365;

    public record Created(Pat pat, String token) {}

    public record CreatedBot(MemberEntity member, String token) {}

    public record Exchange(MemberEntity member, JwtService.IssuedToken accessToken, Set<String> scopes) {}

    public static class InvalidException extends RuntimeException {
        public InvalidException(String message) { super(message); }
    }

    public static class NotFoundException extends RuntimeException {
        public NotFoundException() { super("no such token"); }
    }

    /** One error for every exchange failure, so a caller learns nothing about why. */
    public static class InvalidTokenException extends RuntimeException {
        public InvalidTokenException() { super("invalid personal access token"); }
    }

    private final PersonalAccessTokenStore store;
    private final MemberRepository members;
    private final MemberService memberService;
    private final JwtService jwt;
    private final EntityManager em;
    private final Duration accessTtl;
    private final SecureRandom random = new SecureRandom();

    public PatService(PersonalAccessTokenStore store, MemberRepository members, MemberService memberService,
                      JwtService jwt, EntityManager em, @Value("${token.access-ttl-minutes}") long accessTtlMinutes) {
        this.store = store;
        this.members = members;
        this.memberService = memberService;
        this.jwt = jwt;
        this.em = em;
        this.accessTtl = Duration.ofMinutes(accessTtlMinutes);
    }

    /** Makes a token for a member. The raw token is returned once and never stored. */
    @Transactional
    public Created create(UUID ownerId, String name, Set<String> scopes, int expiresInDays) {
        MemberEntity owner = members.findById(ownerId).orElseThrow(NotFoundException::new);
        if (!owner.isActive()) {
            throw new InvalidException("the member is deactivated");
        }
        boolean bot = "bot".equals(owner.getKind());
        return insert(owner.getId(), name, scopes, expiresInDays, bot ? BOT_SCOPES : HUMAN_SCOPES);
    }

    /** Makes an agent: a bot member with no roles, no email and no password, and its first token. */
    @Transactional
    public CreatedBot createBot(String name, Set<String> scopes, int expiresInDays) {
        String cleanName = check(name, scopes, expiresInDays, BOT_SCOPES);   // before anything is saved
        MemberEntity bot = memberService.create("bot", cleanName, null, null, Set.of());
        Created created = insert(bot.getId(), cleanName, scopes, expiresInDays, BOT_SCOPES);
        return new CreatedBot(bot, created.token());
    }

    @Transactional(readOnly = true)
    public List<Pat> list(UUID ownerId) {
        return store.findByMember(ownerId);
    }

    /** Revokes one of the owner's own tokens. Doing it twice is fine; someone else's token looks missing. */
    @Transactional
    public void revoke(UUID ownerId, UUID tokenId) {
        if (!store.revoke(tokenId, ownerId, Instant.now())) {
            throw new NotFoundException();
        }
    }

    /**
     * Trades a token for a signed one that carries the owner's current roles and the token's
     * scopes. It lives at most as long as an access token, and never past the token's own expiry.
     * A person's token only works while they are still a Mentor or Admin.
     */
    @Transactional
    public Exchange exchange(String raw) {
        if (raw == null || !raw.trim().startsWith(TOKEN_PREFIX)) throw new InvalidTokenException();
        Pat pat = store.findByHash(SessionService.hash(raw.trim())).orElseThrow(InvalidTokenException::new);
        Instant now = Instant.now();
        if (pat.revokedAt() != null || !pat.expiresAt().isAfter(now)) throw new InvalidTokenException();
        MemberEntity owner = members.findById(pat.memberId()).orElseThrow(InvalidTokenException::new);
        if (!owner.isActive()) throw new InvalidTokenException();
        boolean human = "human".equals(owner.getKind());
        if (human && !owner.getRoles().contains("mentor") && !owner.getRoles().contains("admin")) {
            throw new InvalidTokenException();
        }
        store.touch(pat.id(), now);
        Duration ttl = Duration.between(now, pat.expiresAt());
        if (ttl.compareTo(accessTtl) > 0) ttl = accessTtl;
        JwtService.IssuedToken access = jwt.issue(owner.getId(), owner.getRoles(), pat.scopes(), ttl);
        return new Exchange(owner, access, pat.scopes());
    }

    private Created insert(UUID ownerId, String name, Set<String> scopes, int days, Set<String> allowed) {
        String cleanName = check(name, scopes, days, allowed);
        em.flush();   // the owner may have been saved a moment ago through JPA, and the token row refers to it
        byte[] bytes = new byte[32];
        random.nextBytes(bytes);
        String raw = TOKEN_PREFIX + Base64.getUrlEncoder().withoutPadding().encodeToString(bytes);
        UUID id = UUID.randomUUID();
        store.insert(id, ownerId, cleanName, SessionService.hash(raw), scopes, Instant.now().plus(Duration.ofDays(days)));
        return new Created(store.findById(id).orElseThrow(), raw);
    }

    /** Returns the cleaned name, or throws InvalidException. */
    private static String check(String name, Set<String> scopes, int days, Set<String> allowed) {
        String clean = name == null ? "" : name.trim();
        if (clean.isEmpty() || clean.length() > MAX_NAME) {
            throw new InvalidException("name is required and at most " + MAX_NAME + " characters");
        }
        if (scopes.isEmpty()) {
            throw new InvalidException("at least one scope is required");
        }
        for (String scope : scopes) {
            if (!allowed.contains(scope)) {
                throw new InvalidException("scope " + scope + " is not allowed for this token; allowed: " + new TreeSet<>(allowed));
            }
        }
        if (days < 1 || days > MAX_DAYS) {
            throw new InvalidException("expires_in_days must be between 1 and " + MAX_DAYS);
        }
        return clean;
    }
}
