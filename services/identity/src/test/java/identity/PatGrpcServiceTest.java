package identity;

import com.google.protobuf.Empty;
import contracts.identity.CreateBotMemberRequest;
import contracts.identity.CreateBotMemberResponse;
import contracts.identity.CreatePatRequest;
import contracts.identity.CreatePatResponse;
import contracts.identity.ListPatResponse;
import contracts.identity.MemberKind;
import contracts.identity.PatClaims;
import contracts.identity.RevokePatRequest;
import contracts.identity.Role;
import contracts.identity.ValidatePatRequest;
import identity.auth.CallContext;
import identity.member.MemberEntity;
import identity.member.MemberService;
import io.grpc.Context;
import io.grpc.Status;
import io.grpc.stub.StreamObserver;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.transaction.annotation.Transactional;

import java.util.Set;
import java.util.UUID;
import java.util.function.Consumer;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class PatGrpcServiceTest {

    @Autowired IdentityGrpcService service;
    @Autowired MemberService memberService;

    /** Collects what a gRPC method sends back. */
    static final class Capture<T> implements StreamObserver<T> {
        T value;
        Throwable error;
        @Override public void onNext(T v) { value = v; }
        @Override public void onError(Throwable t) { error = t; }
        @Override public void onCompleted() {}
        Status.Code code() { return error == null ? Status.Code.OK : Status.fromThrowable(error).getCode(); }
    }

    private <T> Capture<T> asCaller(CallContext.Caller caller, Consumer<StreamObserver<T>> call) {
        Capture<T> out = new Capture<>();
        Context.current().withValue(CallContext.CALLER, caller).run(() -> call.accept(out));
        return out;
    }

    private MemberEntity newMember(String... roles) {
        return memberService.create("human", "Pat Grpc", "pat-grpc-" + UUID.randomUUID() + "@forge.local", null, Set.of(roles));
    }

    private static CallContext.Caller caller(MemberEntity member, String... roles) {
        return new CallContext.Caller(member.getId().toString(), Set.of(roles));
    }

    private static CreatePatRequest request(String... scopes) {
        return CreatePatRequest.newBuilder().setName("tool").addAllScopes(java.util.List.of(scopes)).setExpiresInDays(30).build();
    }

    @Test
    void onlyMentorsAndAdminsManageTokensAndOnlyTheirOwn() {
        MemberEntity developer = newMember("developer");
        MemberEntity mentor = newMember("mentor");
        MemberEntity other = newMember("mentor");

        assertEquals(Status.Code.PERMISSION_DENIED, this.<CreatePatResponse>asCaller(caller(developer, "developer"),
                o -> service.createPersonalAccessToken(request("tasks:read"), o)).code());
        assertEquals(Status.Code.PERMISSION_DENIED, this.<ListPatResponse>asCaller(caller(developer, "developer"),
                o -> service.listPersonalAccessTokens(Empty.getDefaultInstance(), o)).code());
        assertEquals(Status.Code.PERMISSION_DENIED, this.<Empty>asCaller(caller(developer, "developer"),
                o -> service.revokePersonalAccessToken(RevokePatRequest.newBuilder().setId(UUID.randomUUID().toString()).build(), o)).code());

        Capture<CreatePatResponse> created = asCaller(caller(mentor, "mentor"),
                o -> service.createPersonalAccessToken(request("tasks:read", "tasks:write"), o));
        assertEquals(Status.Code.OK, created.code());
        assertTrue(created.value.getToken().startsWith("forge_pat_"));

        Capture<ListPatResponse> listed = asCaller(caller(mentor, "mentor"),
                o -> service.listPersonalAccessTokens(Empty.getDefaultInstance(), o));
        assertEquals(1, listed.value.getTokensCount());
        assertEquals(created.value.getId(), listed.value.getTokens(0).getId());
        assertEquals(java.util.List.of("tasks:read", "tasks:write"), listed.value.getTokens(0).getScopesList());
        assertFalse(listed.value.toString().contains(created.value.getToken()), "the secret is never listed");
        assertFalse(listed.value.getTokens(0).hasRevokedAt());

        RevokePatRequest revoke = RevokePatRequest.newBuilder().setId(created.value.getId()).build();
        assertEquals(Status.Code.NOT_FOUND, this.<Empty>asCaller(caller(other, "mentor"), o -> service.revokePersonalAccessToken(revoke, o)).code());
        assertEquals(Status.Code.OK, this.<Empty>asCaller(caller(mentor, "mentor"), o -> service.revokePersonalAccessToken(revoke, o)).code());
        Capture<ListPatResponse> after = asCaller(caller(mentor, "mentor"), o -> service.listPersonalAccessTokens(Empty.getDefaultInstance(), o));
        assertTrue(after.value.getTokens(0).hasRevokedAt());
    }

    @Test
    void badTokenRequestsGetTheRightStatus() {
        CallContext.Caller mentor = caller(newMember("mentor"), "mentor");

        for (CreatePatRequest bad : new CreatePatRequest[]{
                request(),                                              // no scopes
                request("agents:log"),                                  // an agent scope for a person
                request("tasks:delete"),                                // unknown scope
                CreatePatRequest.newBuilder().setName("t").addScopes("tasks:read").build(),   // no expiry
                CreatePatRequest.newBuilder().setName(" ").addScopes("tasks:read").setExpiresInDays(7).build()}) {
            assertEquals(Status.Code.INVALID_ARGUMENT,
                    this.<CreatePatResponse>asCaller(mentor, o -> service.createPersonalAccessToken(bad, o)).code());
        }
        assertEquals(Status.Code.INVALID_ARGUMENT, this.<Empty>asCaller(mentor,
                o -> service.revokePersonalAccessToken(RevokePatRequest.newBuilder().setId("nope").build(), o)).code());
    }

    @Test
    void validatingATokenGivesScopedClaimsAndEveryFailureLooksTheSame() {
        MemberEntity mentor = newMember("mentor");
        Capture<CreatePatResponse> created = asCaller(caller(mentor, "mentor"),
                o -> service.createPersonalAccessToken(request("tasks:read"), o));

        Capture<PatClaims> claims = new Capture<>();
        service.validatePersonalAccessToken(ValidatePatRequest.newBuilder().setToken(created.value.getToken()).build(), claims);
        assertEquals(Status.Code.OK, claims.code());
        assertEquals(mentor.getId().toString(), claims.value.getMemberId());
        assertEquals(java.util.List.of(Role.ROLE_MENTOR), claims.value.getRolesList());
        assertEquals(java.util.List.of("tasks:read"), claims.value.getScopesList());
        assertFalse(claims.value.getAccessToken().isEmpty());
        assertTrue(claims.value.hasAccessExpiresAt());

        Capture<PatClaims> unknown = new Capture<>();
        service.validatePersonalAccessToken(ValidatePatRequest.newBuilder().setToken("forge_pat_nope").build(), unknown);
        assertEquals(Status.Code.UNAUTHENTICATED, unknown.code());
        assertEquals("invalid personal access token", Status.fromThrowable(unknown.error).getDescription());
    }

    @Test
    void onlyAdminsCreateAgents() {
        CallContext.Caller mentor = caller(newMember("mentor"), "mentor");
        CallContext.Caller admin = caller(newMember("admin"), "admin");
        CreateBotMemberRequest make = CreateBotMemberRequest.newBuilder()
                .setName("Grpc bot").addScopes("agents:log").addScopes("tasks:read").setExpiresInDays(90).build();

        assertEquals(Status.Code.PERMISSION_DENIED, this.<CreateBotMemberResponse>asCaller(mentor, o -> service.createBotMember(make, o)).code());

        Capture<CreateBotMemberResponse> made = asCaller(admin, o -> service.createBotMember(make, o));
        assertEquals(Status.Code.OK, made.code());
        assertEquals(MemberKind.MEMBER_KIND_BOT, made.value.getMember().getKind());
        assertEquals("Grpc bot", made.value.getMember().getDisplayName());
        assertTrue(made.value.getMember().getActive());
        assertTrue(made.value.getToken().startsWith("forge_pat_"));

        CreateBotMemberRequest approving = make.toBuilder().addScopes("tasks:approve").build();
        assertEquals(Status.Code.INVALID_ARGUMENT, this.<CreateBotMemberResponse>asCaller(admin, o -> service.createBotMember(approving, o)).code());
    }
}
