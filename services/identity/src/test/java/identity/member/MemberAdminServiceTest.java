package identity.member;

import com.google.protobuf.util.JsonFormat;
import contracts.events.EventEnvelope;
import contracts.identity.Role;
import identity.auth.SessionService;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.transaction.annotation.Transactional;

import java.util.ArrayList;
import java.util.List;
import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class MemberAdminServiceTest {

    @Autowired MemberService memberService;
    @Autowired MemberAdminService admin;
    @Autowired SessionService sessions;
    @Autowired JdbcTemplate jdbc;
    @Autowired jakarta.persistence.EntityManager em;

    private MemberEntity newMember(String kind, String name, Set<String> roles) {
        return memberService.create(kind, name, kind.equals("bot") ? null : "admin-test-" + UUID.randomUUID() + "@forge.local", null, roles);
    }

    private List<EventEnvelope> events(UUID memberId, String type) throws Exception {
        List<EventEnvelope> out = new ArrayList<>();
        em.flush();   // the events were saved through JPA: make them visible to the query below
        List<String> payloads = jdbc.queryForList(
                "select payload::text from outbox_events where type = ? and payload::text like ?",
                String.class, type, "%" + memberId + "%");
        for (String json : payloads) {
            EventEnvelope.Builder builder = EventEnvelope.newBuilder();
            JsonFormat.parser().ignoringUnknownFields().merge(json, builder);
            out.add(builder.build());
        }
        return out;
    }

    @Test
    void settingRolesReplacesThemBumpsTheVersionAndPublishesAnEvent() throws Exception {
        MemberEntity member = newMember("human", "Roles Test", Set.of("developer"));
        long before = member.getVersion();

        MemberEntity changed = admin.setRoles(member.getId(), Set.of("mentor", "developer"));

        assertEquals(Set.of("mentor", "developer"), changed.getRoles());
        assertEquals(before + 1, changed.getVersion());
        List<EventEnvelope> sent = events(member.getId(), "member.roles_changed");
        assertEquals(1, sent.size());
        var payload = sent.get(0).getMemberRolesChanged();
        assertEquals(member.getId().toString(), payload.getMemberId());
        assertEquals(List.of(Role.ROLE_DEVELOPER, Role.ROLE_MENTOR), payload.getRolesList());
        assertEquals(changed.getVersion(), payload.getVersion());
        assertEquals("identity", sent.get(0).getProducer());
    }

    @Test
    void theSameRolesAgainChangeNothingAndPublishNothing() throws Exception {
        MemberEntity member = newMember("human", "Roles Test", Set.of("developer"));
        long before = member.getVersion();

        MemberEntity same = admin.setRoles(member.getId(), Set.of("developer"));

        assertEquals(before, same.getVersion());
        assertTrue(events(member.getId(), "member.roles_changed").isEmpty());
    }

    @Test
    void rolesThatCannotBeSetAreRefused() {
        MemberEntity human = newMember("human", "Roles Test", Set.of("developer"));
        MemberEntity bot = newMember("bot", "Agent Test", Set.of());
        MemberEntity gone = newMember("human", "Gone Test", Set.of("developer"));
        admin.deactivate(gone.getId());

        assertThrows(MemberAdminService.NotFoundException.class, () -> admin.setRoles(UUID.randomUUID(), Set.of("mentor")));
        assertThrows(MemberAdminService.InvalidException.class, () -> admin.setRoles(human.getId(), Set.of("owner")));
        assertThrows(MemberAdminService.InvalidException.class, () -> admin.setRoles(bot.getId(), Set.of("mentor")));
        assertThrows(MemberAdminService.RuleException.class, () -> admin.setRoles(gone.getId(), Set.of("mentor")));
    }

    @Test
    void theLastActiveAdminKeepsTheirRoleAndStaysActive() {
        MemberEntity only = newMember("human", "Only Admin", Set.of("admin"));
        // Inside this rolled-back test, make this member the only active admin.
        jdbc.update("update members set active = false where id <> ? and id in (select member_id from member_roles where role = 'admin')", only.getId());

        assertThrows(MemberAdminService.RuleException.class, () -> admin.setRoles(only.getId(), Set.of("mentor")));
        assertThrows(MemberAdminService.RuleException.class, () -> admin.deactivate(only.getId()));

        MemberEntity second = newMember("human", "Second Admin", Set.of("admin"));
        MemberEntity demoted = admin.setRoles(only.getId(), Set.of("mentor"));
        assertEquals(Set.of("mentor"), demoted.getRoles());
        assertThrows(MemberAdminService.RuleException.class, () -> admin.deactivate(second.getId()));
    }

    @Test
    void deactivatingEndsSessionsBumpsTheVersionAndPublishesAnEvent() throws Exception {
        MemberEntity member = newMember("human", "Deactivate Test", Set.of("developer"));
        SessionService.Session session = sessions.open(member);
        long before = member.getVersion();

        MemberEntity gone = admin.deactivate(member.getId());

        assertFalse(gone.isActive());
        assertEquals(before + 1, gone.getVersion());
        assertThrows(SessionService.InvalidRefreshTokenException.class, () -> sessions.refresh(session.refreshToken()));
        List<EventEnvelope> sent = events(member.getId(), "member.deactivated");
        assertEquals(1, sent.size());
        var summary = sent.get(0).getMemberDeactivated().getMember();
        assertEquals(member.getId().toString(), summary.getId());
        assertFalse(summary.getActive());
        assertEquals(gone.getVersion(), summary.getVersion());
    }

    @Test
    void deactivatingTwiceChangesNothingTheSecondTime() throws Exception {
        MemberEntity member = newMember("human", "Deactivate Test", Set.of("developer"));
        long version = admin.deactivate(member.getId()).getVersion();

        MemberEntity again = admin.deactivate(member.getId());

        assertEquals(version, again.getVersion());
        assertEquals(1, events(member.getId(), "member.deactivated").size());
        assertThrows(MemberAdminService.NotFoundException.class, () -> admin.deactivate(UUID.randomUUID()));
    }

    @Test
    void searchFindsActiveHumansByNameIgnoringCaseAndSortsThem() {
        String tag = "Zq" + UUID.randomUUID().toString().replace("-", "").substring(0, 10);
        newMember("human", tag + " Beta", Set.of("mentor"));
        newMember("human", tag + " Alpha", Set.of("developer"));
        newMember("bot", tag + " Bot", Set.of());
        MemberEntity gone = newMember("human", tag + " Gone", Set.of("developer"));
        admin.deactivate(gone.getId());

        List<MemberEntity> found = admin.search(tag.toLowerCase(), null, 10);

        assertEquals(List.of(tag + " Alpha", tag + " Beta"), found.stream().map(MemberEntity::getDisplayName).toList());
        assertEquals(List.of(tag + " Beta"), admin.search(tag, "mentor", 10).stream().map(MemberEntity::getDisplayName).toList());
        assertEquals(1, admin.search(tag, null, 1).size());
        assertTrue(admin.search(tag + " nobody", null, 10).isEmpty());
    }

    @Test
    void searchTreatsPercentAndUnderscoreAsPlainCharacters() {
        String tag = "Zq" + UUID.randomUUID().toString().replace("-", "").substring(0, 10);
        newMember("human", tag + " Plain", Set.of("developer"));
        newMember("human", tag + "%Percent", Set.of("developer"));

        assertEquals(1, admin.search(tag + "%", null, 10).size());
        assertEquals(0, admin.search(tag + "_", null, 10).size());
        assertTrue(admin.search("%", null, 50).stream().allMatch(m -> m.getDisplayName().contains("%")));
    }
}
