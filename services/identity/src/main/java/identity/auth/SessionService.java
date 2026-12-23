package identity.auth;

import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.token.JwtService;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.nio.charset.StandardCharsets;
import java.security.MessageDigest;
import java.security.NoSuchAlgorithmException;
import java.security.SecureRandom;
import java.time.Duration;
import java.time.Instant;
import java.util.Base64;
import java.util.HexFormat;
import java.util.UUID;

/** Sessions: an access token plus a refresh token that is stored hashed and used up when it is used. */
@Service
public class SessionService {

    public record Session(MemberEntity member, JwtService.IssuedToken accessToken, String refreshToken) {}

    /** One error for every refresh failure, so a caller learns nothing about why. */
    public static class InvalidRefreshTokenException extends RuntimeException {
        public InvalidRefreshTokenException() { super("invalid or expired refresh token"); }
    }

    private final RefreshTokenRepository tokens;
    private final MemberRepository members;
    private final JwtService jwt;
    private final Duration refreshTtl;
    private final SecureRandom random = new SecureRandom();

    public SessionService(RefreshTokenRepository tokens, MemberRepository members, JwtService jwt,
                          @Value("${token.refresh-ttl-days}") long refreshTtlDays) {
        this.tokens = tokens;
        this.members = members;
        this.jwt = jwt;
        this.refreshTtl = Duration.ofDays(refreshTtlDays);
    }

    /** Makes and stores a new refresh token. The raw value is returned once and never stored. */
    @Transactional
    public String newRefreshToken(MemberEntity member) {
        byte[] bytes = new byte[32];
        random.nextBytes(bytes);
        String raw = Base64.getUrlEncoder().withoutPadding().encodeToString(bytes);
        tokens.save(new RefreshTokenEntity(member.getId(), hash(raw), Instant.now().plus(refreshTtl)));
        return raw;
    }

    /** Starts a session for a member who has just proved who they are. */
    @Transactional
    public Session open(MemberEntity member) {
        return new Session(member, jwt.issue(member.getId(), member.getRoles()), newRefreshToken(member));
    }

    /**
     * Trades a refresh token for a new session; the old token is used up. The token is claimed in
     * one statement, so two refreshes at the same moment cannot both succeed.
     */
    @Transactional
    public Session refresh(String raw) {
        if (raw == null || raw.isBlank()) throw new InvalidRefreshTokenException();
        String hash = hash(raw.trim());
        RefreshTokenEntity stored = tokens.findByTokenHash(hash).orElseThrow(InvalidRefreshTokenException::new);
        if (tokens.claim(hash, Instant.now()) != 1) throw new InvalidRefreshTokenException();
        MemberEntity member = members.findById(stored.getMemberId()).orElseThrow(InvalidRefreshTokenException::new);
        if (!member.isActive()) throw new InvalidRefreshTokenException();
        return open(member);
    }

    /** Revokes the caller's own refresh token. Doing it twice is fine; someone else's or an unknown token is refused. */
    @Transactional
    public void logout(String callerMemberId, String raw) {
        if (raw == null || raw.isBlank()) throw new InvalidRefreshTokenException();
        String hash = hash(raw.trim());
        RefreshTokenEntity stored = tokens.findByTokenHash(hash).orElseThrow(InvalidRefreshTokenException::new);
        if (!stored.getMemberId().toString().equals(callerMemberId)) throw new InvalidRefreshTokenException();
        tokens.claim(hash, Instant.now());      // already used up or expired: nothing more to do
    }

    /** Ends every session of a member. Returns how many refresh tokens were revoked. */
    @Transactional
    public int revokeAll(UUID memberId) {
        return tokens.revokeAllOf(memberId, Instant.now());
    }

    public static String hash(String raw) {
        try {
            byte[] digest = MessageDigest.getInstance("SHA-256").digest(raw.getBytes(StandardCharsets.UTF_8));
            return HexFormat.of().formatHex(digest);
        } catch (NoSuchAlgorithmException e) {
            throw new IllegalStateException(e);
        }
    }
}
