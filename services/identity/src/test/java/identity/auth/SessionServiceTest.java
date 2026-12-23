package identity.auth;

import identity.member.MemberAdminService;
import identity.member.MemberEntity;
import identity.member.MemberService;
import identity.token.JwtService;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.transaction.annotation.Transactional;

import java.time.Instant;
import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class SessionServiceTest {

    @Autowired MemberService memberService;
    @Autowired MemberAdminService admin;
    @Autowired SessionService sessions;
    @Autowired RefreshTokenRepository tokens;
    @Autowired JwtService jwt;

    private MemberEntity newMember(String... roles) {
        return memberService.create("human", "Session Test", "session-" + UUID.randomUUID() + "@forge.local", null, Set.of(roles));
    }

    @Test
    void openGivesAnAccessTokenAndARefreshTokenStoredOnlyAsAHash() {
        MemberEntity member = newMember("mentor");

        SessionService.Session session = sessions.open(member);

        assertEquals(member.getId().toString(), jwt.verify(session.accessToken().token()).memberId());
        assertTrue(session.refreshToken().length() >= 40);
        assertTrue(tokens.findByTokenHash(session.refreshToken()).isEmpty(), "the raw token must not be stored");
        RefreshTokenEntity stored = tokens.findByTokenHash(SessionService.hash(session.refreshToken())).orElseThrow();
        assertEquals(member.getId(), stored.getMemberId());
        assertNull(stored.getRevokedAt());
        assertTrue(stored.getExpiresAt().isAfter(Instant.now().plusSeconds(6 * 24 * 3600)), "about a week");
    }

    @Test
    void refreshingUsesUpTheTokenAndGivesTheCurrentRoles() {
        MemberEntity member = newMember("developer");
        SessionService.Session first = sessions.open(member);
        admin.setRoles(member.getId(), Set.of("mentor"));

        SessionService.Session second = sessions.refresh(first.refreshToken());

        assertNotEquals(first.refreshToken(), second.refreshToken());
        assertEquals(Set.of("mentor"), jwt.verify(second.accessToken().token()).roles());
        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(first.refreshToken()));
        assertNotNull(sessions.refresh(second.refreshToken()), "the new token works");
    }

    @Test
    void unknownBlankExpiredAndRevokedTokensAreRefused() {
        MemberEntity member = newMember("developer");
        tokens.save(new RefreshTokenEntity(member.getId(), SessionService.hash("expired"), Instant.now().minusSeconds(60)));
        String revoked = sessions.newRefreshToken(member);
        sessions.logout(member.getId().toString(), revoked);

        for (String token : new String[]{"never-issued", "", "   ", null, "expired", revoked}) {
            assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(token),
                    "token: " + token);
        }
    }

    @Test
    void aDeactivatedMembersTokensAreRefused() {
        MemberEntity member = newMember("developer");
        SessionService.Session session = sessions.open(member);

        admin.deactivate(member.getId());

        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(session.refreshToken()));
        String late = sessions.newRefreshToken(member);   // even one issued after: the member is inactive
        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(late));
    }

    @Test
    void logoutRevokesOnlyTheCallersOwnTokenAndRepeatsAreFine() {
        MemberEntity member = newMember("developer");
        MemberEntity other = newMember("developer");
        String token = sessions.newRefreshToken(member);
        String othersToken = sessions.newRefreshToken(other);

        assertThrows(SessionService.InvalidRefreshTokenException.class,
                () -> sessions.logout(member.getId().toString(), othersToken));
        assertThrows(SessionService.InvalidRefreshTokenException.class,
                () -> sessions.logout(member.getId().toString(), "never-issued"));

        sessions.logout(member.getId().toString(), token);
        sessions.logout(member.getId().toString(), token);   // already revoked: still fine
        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(token));
        assertNotNull(sessions.refresh(othersToken), "the other member's token is untouched");
    }

    @Test
    void revokeAllEndsEverySessionOfAMember() {
        MemberEntity member = newMember("developer");
        String one = sessions.newRefreshToken(member);
        String two = sessions.newRefreshToken(member);

        assertEquals(2, sessions.revokeAll(member.getId()));

        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(one));
        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(two));
        assertEquals(0, sessions.revokeAll(member.getId()));
    }
}
