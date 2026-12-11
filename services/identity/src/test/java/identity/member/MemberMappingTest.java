package identity.member;

import contracts.identity.Member;
import contracts.identity.MemberKind;
import contracts.identity.MemberSummary;
import contracts.identity.Role;
import org.junit.jupiter.api.Test;

import java.util.Set;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.junit.jupiter.api.Assertions.assertTrue;

class MemberMappingTest {

    @Test
    void emailIsHiddenUnlessAsked() {
        MemberEntity m = new MemberEntity("human", "Riya", "riya@forge.local", null);
        m.grantRole("mentor");
        m.grantRole("developer");

        Member hidden = MemberService.toMember(m, false);
        Member shown = MemberService.toMember(m, true);

        assertEquals("", hidden.getEmail());
        assertEquals("riya@forge.local", shown.getEmail());
        assertEquals(Set.of(Role.ROLE_MENTOR, Role.ROLE_DEVELOPER), Set.copyOf(hidden.getRolesList()));
    }

    @Test
    void botKindAndVersionAreMapped() {
        MemberEntity bot = new MemberEntity("bot", "Triage Agent", null, null);
        bot.touch();   // version 1 -> 2

        MemberSummary summary = MemberService.toSummary(bot);

        assertEquals(MemberKind.MEMBER_KIND_BOT, summary.getKind());
        assertEquals(2, summary.getVersion());
        assertTrue(summary.getActive());
    }

    @Test
    void unknownRoleInTheDatabaseFailsLoudly() {
        MemberEntity m = new MemberEntity("human", "X", "x@forge.local", null);
        m.grantRole("root");

        assertThrows(IllegalStateException.class, () -> MemberService.toMember(m, false));
    }
}