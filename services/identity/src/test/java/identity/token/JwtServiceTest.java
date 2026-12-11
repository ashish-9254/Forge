package identity.token;

import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;

import java.time.Duration;
import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

// Needs the identity database running (docker compose up -d).
// grpc.port=0 picks a free port, so this works even while bootRun holds 9001.
@SpringBootTest(properties = "grpc.port=0")
class JwtServiceTest {

    @Autowired
    JwtService jwt;

    @Test
    void issuedTokenVerifies() {
        UUID id = UUID.randomUUID();
        JwtService.IssuedToken issued = jwt.issue(id, Set.of("admin", "mentor"));

        JwtService.VerifiedToken verified = jwt.verify(issued.token());

        assertEquals(id.toString(), verified.memberId());
        assertEquals(Set.of("admin", "mentor"), verified.roles());
        assertEquals(issued.expiresAt(), verified.expiresAt());
    }

    @Test
    void tokenWithSwappedPayloadIsRejected() {
        String[] mine = jwt.issue(UUID.randomUUID(), Set.of("developer")).token().split("\\.");
        String[] other = jwt.issue(UUID.randomUUID(), Set.of("admin")).token().split("\\.");
        String forged = mine[0] + "." + other[1] + "." + mine[2];   // someone else's claims, my signature

        assertThrows(JwtService.InvalidTokenException.class, () -> jwt.verify(forged));
    }

    @Test
    void expiredTokenIsRejected() {
        String expired = jwt.issue(UUID.randomUUID(), Set.of("admin"), Duration.ofSeconds(-10)).token();

        assertThrows(JwtService.InvalidTokenException.class, () -> jwt.verify(expired));
    }

    @Test
    void garbageIsRejected() {
        assertThrows(JwtService.InvalidTokenException.class, () -> jwt.verify("not.a.token"));
    }
}