package identity.token;

import contracts.identity.Claims;
import contracts.identity.Role;
import contracts.identity.ValidateTokenRequest;
import identity.IdentityGrpcService;
import identity.member.MemberAdminService;
import identity.member.MemberEntity;
import identity.member.MemberService;
import io.grpc.Status;
import io.grpc.stub.StreamObserver;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.transaction.annotation.Transactional;

import java.time.Duration;
import java.util.List;
import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class TokenValidationServiceTest {

    @Autowired TokenValidationService validation;
    @Autowired IdentityGrpcService grpc;
    @Autowired JwtService jwt;
    @Autowired MemberService memberService;
    @Autowired MemberAdminService admin;

    private MemberEntity newMember(String... roles) {
        return memberService.create("human", "Validate Test", "validate-" + UUID.randomUUID() + "@forge.local", null, Set.of(roles));
    }

    @Test
    void aValidTokenGivesTheMembersCurrentRolesNotTheOnesInTheToken() {
        MemberEntity member = newMember("developer");
        JwtService.IssuedToken token = jwt.issue(member.getId(), Set.of("developer"));
        admin.setRoles(member.getId(), Set.of("mentor"));

        TokenValidationService.Validated validated = validation.validate("  " + token.token() + " ");

        assertEquals(member.getId(), validated.member().getId());
        assertEquals(Set.of("mentor"), validated.member().getRoles());
        assertEquals(token.expiresAt(), validated.expiresAt());
    }

    @Test
    void everyKindOfBadTokenIsRefusedTheSameWay() {
        MemberEntity member = newMember("developer");
        MemberEntity gone = newMember("developer");
        String expired = jwt.issue(member.getId(), Set.of("developer"), Duration.ofSeconds(-5)).token();
        String scoped = jwt.issue(member.getId(), Set.of("developer"), Set.of("tasks:read"), Duration.ofMinutes(5)).token();
        String unknownMember = jwt.issue(UUID.randomUUID(), Set.of("developer")).token();
        String ofGone = jwt.issue(gone.getId(), Set.of("developer")).token();
        admin.deactivate(gone.getId());

        for (String token : new String[]{expired, scoped, unknownMember, ofGone, "x.y.z", "not a token", "", "   ", null}) {
            assertThrows(TokenValidationService.InvalidTokenException.class, () -> validation.validate(token), "token: " + token);
        }
    }

    @Test
    void theGrpcCallAnswersWithClaimsOrUnauthenticated() {
        MemberEntity member = newMember("mentor", "developer");
        String token = jwt.issue(member.getId(), Set.of("mentor", "developer")).token();

        Capture<Claims> ok = new Capture<>();
        grpc.validateToken(ValidateTokenRequest.newBuilder().setToken(token).build(), ok);
        assertEquals(Status.Code.OK, ok.code());
        assertEquals(member.getId().toString(), ok.value.getMemberId());
        assertEquals(List.of(Role.ROLE_DEVELOPER, Role.ROLE_MENTOR), ok.value.getRolesList());
        assertEquals(true, ok.value.hasExpiresAt());

        Capture<Claims> bad = new Capture<>();
        grpc.validateToken(ValidateTokenRequest.newBuilder().setToken("garbage").build(), bad);
        assertEquals(Status.Code.UNAUTHENTICATED, bad.code());
        assertEquals("invalid or expired token", Status.fromThrowable(bad.error).getDescription());
    }

    static final class Capture<T> implements StreamObserver<T> {
        T value;
        Throwable error;
        @Override public void onNext(T v) { value = v; }
        @Override public void onError(Throwable t) { error = t; }
        @Override public void onCompleted() {}
        Status.Code code() { return error == null ? Status.Code.OK : Status.fromThrowable(error).getCode(); }
    }
}
