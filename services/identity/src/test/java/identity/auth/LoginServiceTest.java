package identity.auth;

import identity.member.MemberEntity;
import identity.member.MemberService;
import identity.token.JwtService;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.transaction.annotation.Transactional;

import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class LoginServiceTest {

    @Autowired MemberService memberService;
    @Autowired LoginService loginService;
    @Autowired PasswordEncoder encoder;
    @Autowired JwtService jwt;

    private String newMember(String passwordHash) {
        String email = "test-" + UUID.randomUUID() + "@forge.local";
        memberService.create("human", "Test User", email, passwordHash, Set.of("mentor"));
        return email;
    }

    @Test
    void correctPasswordReturnsAVerifiableToken() {
        String email = newMember(encoder.encode("correct-password"));

        LoginService.LoginResult result = loginService.login(email, "correct-password");

        JwtService.VerifiedToken token = jwt.verify(result.accessToken().token());
        assertEquals(result.member().getId().toString(), token.memberId());
        assertEquals(Set.of("mentor"), token.roles());
    }

    @Test
    void emailIsCaseInsensitive() {
        String email = newMember(encoder.encode("correct-password"));

        loginService.login(email.toUpperCase(), "correct-password");   // must not throw
    }

    @Test
    void wrongPasswordIsRejected() {
        String email = newMember(encoder.encode("correct-password"));

        assertThrows(LoginService.InvalidCredentialsException.class,
                () -> loginService.login(email, "wrong-password"));
    }

    @Test
    void unknownEmailIsRejected() {
        assertThrows(LoginService.InvalidCredentialsException.class,
                () -> loginService.login("nobody@forge.local", "anything"));
    }

    @Test
    void memberWithoutPasswordCannotLogIn() {
        String email = newMember(null);   // e.g. a Channel i member

        assertThrows(LoginService.InvalidCredentialsException.class,
                () -> loginService.login(email, "not-a-real-password"));   // even the dummy hash's password
    }
}