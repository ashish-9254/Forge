package identity.token;

import identity.member.MemberAdminService;
import identity.member.MemberEntity;
import identity.member.MemberService;
import identity.token.PersonalAccessTokenStore.Pat;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Transactional;

import java.time.Duration;
import java.time.Instant;
import java.util.List;
import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class PatServiceTest {

    @Autowired PatService pats;
    @Autowired MemberService memberService;
    @Autowired MemberAdminService admin;
    @Autowired JwtService jwt;
    @Autowired PersonalAccessTokenStore store;
    @Autowired JdbcTemplate jdbc;

    private static final Set<String> READ_WRITE = Set.of("tasks:read", "tasks:write");

    private MemberEntity mentor() {
        return memberService.create("human", "Pat Test", "pat-" + UUID.randomUUID() + "@forge.local", null, Set.of("mentor"));
    }

    @Test
    void aTokenIsReturnedOnceAndStoredOnlyAsAHash() {
        MemberEntity owner = mentor();

        PatService.Created created = pats.create(owner.getId(), "  claude code  ", READ_WRITE, 30);

        assertTrue(created.token().startsWith("forge_pat_"));
        assertTrue(created.token().length() > 40);
        assertTrue(store.findByHash(created.token()).isEmpty(), "the raw token must not be stored");
        Pat stored = store.findByHash(identity.auth.SessionService.hash(created.token())).orElseThrow();
        assertEquals(created.pat().id(), stored.id());
        assertEquals("claude code", stored.name());
        assertEquals(READ_WRITE, stored.scopes());
        assertEquals(owner.getId(), stored.memberId());
        assertNull(stored.revokedAt());
        assertNull(stored.lastUsedAt());
        assertTrue(stored.expiresAt().isAfter(Instant.now().plus(Duration.ofDays(29))));
        assertEquals(List.of(stored.id()), pats.list(owner.getId()).stream().map(Pat::id).toList());
    }

    @Test
    void badRequestsAreRefused() {
        MemberEntity owner = mentor();
        MemberEntity gone = mentor();
        admin.deactivate(gone.getId());

        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "  ", READ_WRITE, 30));
        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "x".repeat(101), READ_WRITE, 30));
        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "t", Set.of(), 30));
        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "t", Set.of("tasks:delete"), 30));
        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "t", Set.of("agents:log"), 30));
        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "t", READ_WRITE, 0));
        assertThrows(PatService.InvalidException.class, () -> pats.create(owner.getId(), "t", READ_WRITE, 366));
        assertThrows(PatService.InvalidException.class, () -> pats.create(gone.getId(), "t", READ_WRITE, 30));
        assertThrows(PatService.NotFoundException.class, () -> pats.create(UUID.randomUUID(), "t", READ_WRITE, 30));
        assertTrue(pats.list(owner.getId()).isEmpty(), "refused requests must leave nothing behind");
    }

    @Test
    void exchangeGivesAScopedShortLivedTokenWithTheOwnersCurrentRoles() {
        MemberEntity owner = mentor();
        PatService.Created created = pats.create(owner.getId(), "tool", READ_WRITE, 30);

        PatService.Exchange exchange = pats.exchange(created.token());

        JwtService.VerifiedToken verified = jwt.verify(exchange.accessToken().token());
        assertEquals(owner.getId().toString(), verified.memberId());
        assertEquals(Set.of("mentor"), verified.roles());
        assertEquals(READ_WRITE, verified.scopes());
        assertTrue(exchange.accessToken().expiresAt().isBefore(Instant.now().plus(Duration.ofMinutes(16))));
        assertNotNull(store.findById(created.pat().id()).orElseThrow().lastUsedAt(), "last use is recorded");
    }

    @Test
    void aNormalLoginTokenHasNoScopesClaim() {
        MemberEntity owner = mentor();
        var login = jwt.issue(owner.getId(), Set.of("mentor"));

        assertNull(jwt.verify(login.token()).scopes());
    }

    @Test
    void theExchangedTokenNeverOutlivesThePersonalAccessToken() {
        MemberEntity owner = mentor();
        PatService.Created created = pats.create(owner.getId(), "tool", READ_WRITE, 30);
        jdbc.update("update personal_access_tokens set expires_at = now() + interval '2 minutes' where id = ?", created.pat().id());

        PatService.Exchange exchange = pats.exchange(created.token());

        assertTrue(exchange.accessToken().expiresAt().isBefore(Instant.now().plus(Duration.ofMinutes(3))));
    }

    @Test
    void unusableTokensAreAllRefusedTheSameWay() {
        MemberEntity owner = mentor();
        PatService.Created revoked = pats.create(owner.getId(), "revoked", READ_WRITE, 30);
        pats.revoke(owner.getId(), revoked.pat().id());
        PatService.Created expired = pats.create(owner.getId(), "expired", READ_WRITE, 30);
        jdbc.update("update personal_access_tokens set expires_at = now() - interval '1 minute' where id = ?", expired.pat().id());
        MemberEntity leaver = mentor();
        PatService.Created ofLeaver = pats.create(leaver.getId(), "leaver", READ_WRITE, 30);
        admin.deactivate(leaver.getId());
        MemberEntity demoted = mentor();
        PatService.Created ofDemoted = pats.create(demoted.getId(), "demoted", READ_WRITE, 30);
        admin.setRoles(demoted.getId(), Set.of("developer"));

        for (String token : new String[]{revoked.token(), expired.token(), ofLeaver.token(), ofDemoted.token(),
                "forge_pat_never-issued", "not-a-pat", "", "   ", null}) {
            assertThrows(PatService.InvalidTokenException.class, () -> pats.exchange(token), "token: " + token);
        }
    }

    @Test
    void onlyTheOwnerRevokesAndRevokingTwiceIsFine() {
        MemberEntity owner = mentor();
        MemberEntity other = mentor();
        PatService.Created created = pats.create(owner.getId(), "tool", READ_WRITE, 30);

        assertThrows(PatService.NotFoundException.class, () -> pats.revoke(other.getId(), created.pat().id()));
        assertThrows(PatService.NotFoundException.class, () -> pats.revoke(owner.getId(), UUID.randomUUID()));
        pats.revoke(owner.getId(), created.pat().id());
        Instant first = store.findById(created.pat().id()).orElseThrow().revokedAt();
        pats.revoke(owner.getId(), created.pat().id());

        assertNotNull(first);
        assertEquals(first, store.findById(created.pat().id()).orElseThrow().revokedAt(), "the first revocation time stays");
        assertThrows(PatService.InvalidTokenException.class, () -> pats.exchange(created.token()));
    }

    @Test
    void listShowsOnlyTheOwnersTokensRevokedOnesIncluded() {
        MemberEntity owner = mentor();
        MemberEntity other = mentor();
        PatService.Created one = pats.create(owner.getId(), "one", READ_WRITE, 30);
        PatService.Created two = pats.create(owner.getId(), "two", Set.of("tasks:read"), 30);
        pats.create(other.getId(), "not mine", READ_WRITE, 30);
        pats.revoke(owner.getId(), one.pat().id());

        List<Pat> listed = pats.list(owner.getId());

        assertEquals(Set.of(one.pat().id(), two.pat().id()), Set.copyOf(listed.stream().map(Pat::id).toList()));
        assertFalse(listed.stream().filter(p -> p.id().equals(one.pat().id())).findFirst().orElseThrow().revokedAt() == null);
    }

    @Test
    void anAgentIsABotMemberWithNoRolesAndAScopedToken() {
        PatService.CreatedBot bot = pats.createBot("  Check bot  ", Set.of("agents:log", "tasks:read"), 90);

        assertEquals("bot", bot.member().getKind());
        assertEquals("Check bot", bot.member().getDisplayName());
        assertTrue(bot.member().isActive());
        assertTrue(bot.member().getRoles().isEmpty());
        assertNull(bot.member().getEmail());
        PatService.Exchange exchange = pats.exchange(bot.token());
        JwtService.VerifiedToken verified = jwt.verify(exchange.accessToken().token());
        assertEquals(bot.member().getId().toString(), verified.memberId());
        assertTrue(verified.roles().isEmpty());
        assertEquals(Set.of("agents:log", "tasks:read"), verified.scopes());

        admin.deactivate(bot.member().getId());
        assertThrows(PatService.InvalidTokenException.class, () -> pats.exchange(bot.token()));
    }

    @Test
    void anAgentNeverGetsApprovalAndBadAgentRequestsSaveNothing() {
        assertThrows(PatService.InvalidException.class, () -> pats.createBot("Bad bot", Set.of("tasks:approve"), 30));
        assertThrows(PatService.InvalidException.class, () -> pats.createBot("Bad bot", Set.of(), 30));
        assertThrows(PatService.InvalidException.class, () -> pats.createBot(" ", Set.of("tasks:read"), 30));
        assertThrows(PatService.InvalidException.class, () -> pats.createBot("Bad bot", Set.of("tasks:read"), 0));
        assertEquals(0, jdbc.queryForObject("select count(*) from members where display_name = 'Bad bot'", Integer.class));
    }
}
