package identity.auth;

import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.member.MemberService;
import io.grpc.StatusRuntimeException;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.test.context.bean.override.mockito.MockitoBean;
import org.springframework.transaction.annotation.Transactional;

import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;
import static org.mockito.Mockito.when;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class ChanneliLoginServiceTest {

    @Autowired ChanneliLoginService channeli;
    @Autowired MemberRepository members;
    @Autowired MemberService memberService;
    @MockitoBean OmniportClient omniport;

    private final String userId = UUID.randomUUID().toString();
    private final String email = "c-" + userId + "@iitr.ac.in";

    private MemberEntity signIn(String name) {
        when(omniport.fetch("code", "uri")).thenReturn(new OmniportClient.Profile(userId, name, email));
        return channeli.login("code", "uri").member();
    }

    @Test
    void theSecondSignInIsTheSameMemberWithTheNewName() {
        MemberEntity first = signIn("Old Name");
        assertEquals(Set.of(), first.getRoles());

        MemberEntity second = signIn("New Name");

        assertEquals(first.getId(), second.getId());
        assertEquals("New Name", second.getDisplayName());
        assertEquals(2, second.getVersion());
    }

    @Test
    void anUnverifiedAccountIsNotTakenOver() {
        MemberEntity other = memberService.create("human", "Unverified", email, "hash", Set.of("admin"));

        MemberEntity signedIn = signIn("Channel i Person");

        assertNotEquals(other.getId(), signedIn.getId());
        assertEquals(null, signedIn.getEmail());
    }

    @Test
    void aDeactivatedMemberStaysOut() {
        signIn("Gone").deactivate();
        assertThrows(StatusRuntimeException.class, () -> signIn("Gone"));
    }
}
