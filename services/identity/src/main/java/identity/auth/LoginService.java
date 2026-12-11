package identity.auth;

import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.token.JwtService;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.stereotype.Service;

@Service
public class LoginService {

    public record LoginResult(MemberEntity member, JwtService.IssuedToken accessToken) {}

    /** One error for every failure, so a caller cannot tell a wrong email from a wrong password. */
    public static class InvalidCredentialsException extends RuntimeException {
        public InvalidCredentialsException() { super("invalid email or password"); }
    }

    private final MemberRepository members;
    private final PasswordEncoder encoder;
    private final JwtService jwt;
    private final String dummyHash;

    public LoginService(MemberRepository members, PasswordEncoder encoder, JwtService jwt) {
        this.members = members;
        this.encoder = encoder;
        this.jwt = jwt;
        this.dummyHash = encoder.encode("not-a-real-password");
    }

    public LoginResult login(String email, String password) {
        String normalized = email == null ? "" : email.trim().toLowerCase();
        MemberEntity member = members.findByEmail(normalized).orElse(null);

        boolean hasPassword = member != null && member.getPasswordHash() != null;
        // Always run one bcrypt check, so an unknown email takes as long as a wrong password.
        boolean passwordOk = encoder.matches(password == null ? "" : password,
                hasPassword ? member.getPasswordHash() : dummyHash);

        if (!hasPassword || !passwordOk || !member.isActive()) {
            throw new InvalidCredentialsException();
        }
        return new LoginResult(member, jwt.issue(member.getId(), member.getRoles()));
    }
}