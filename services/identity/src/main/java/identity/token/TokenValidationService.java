package identity.token;

import identity.member.MemberEntity;
import identity.member.MemberRepository;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.time.Instant;
import java.util.UUID;

/**
 * A server-side look at a login token, for services that want more than local verification: the
 * member must still exist and be active, and their roles are the current ones. Scoped tokens are
 * refused, because the answer has no way to say what they are limited to.
 */
@Service
public class TokenValidationService {

    public record Validated(MemberEntity member, Instant expiresAt) {}

    /** One error for every failure, so a caller learns nothing about why. */
    public static class InvalidTokenException extends RuntimeException {
        public InvalidTokenException() { super("invalid or expired token"); }
    }

    private final JwtService jwt;
    private final MemberRepository members;

    public TokenValidationService(JwtService jwt, MemberRepository members) {
        this.jwt = jwt;
        this.members = members;
    }

    @Transactional(readOnly = true)
    public Validated validate(String token) {
        if (token == null || token.isBlank()) throw new InvalidTokenException();
        JwtService.VerifiedToken verified;
        try {
            verified = jwt.verify(token.trim());
        } catch (JwtService.InvalidTokenException e) {
            throw new InvalidTokenException();
        }
        if (verified.scopes() != null) throw new InvalidTokenException();   // use ValidatePersonalAccessToken for these
        UUID id;
        try {
            id = UUID.fromString(verified.memberId());
        } catch (IllegalArgumentException e) {
            throw new InvalidTokenException();
        }
        MemberEntity member = members.findById(id).filter(MemberEntity::isActive).orElseThrow(InvalidTokenException::new);
        return new Validated(member, verified.expiresAt());
    }
}
