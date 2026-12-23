package identity;

import contracts.identity.DeactivateMemberRequest;
import contracts.identity.LoginRequest;
import contracts.identity.LogoutRequest;
import contracts.identity.Member;
import contracts.identity.RefreshSessionRequest;
import contracts.identity.Role;
import contracts.identity.SearchMembersRequest;
import contracts.identity.SearchMembersResponse;
import contracts.identity.Session;
import contracts.identity.SetRolesRequest;
import identity.auth.CallContext;
import identity.member.MemberEntity;
import identity.member.MemberService;
import io.grpc.Context;
import io.grpc.Status;
import io.grpc.stub.StreamObserver;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;
import org.springframework.security.crypto.password.PasswordEncoder;
import org.springframework.transaction.annotation.Transactional;

import java.util.Set;
import java.util.UUID;
import java.util.function.Consumer;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNotEquals;
import static org.junit.jupiter.api.Assertions.assertNotNull;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

// Needs the identity database running. Rolled back after each test.
@SpringBootTest(properties = "grpc.port=0")
@Transactional
class IdentityGrpcServiceTest {

    @Autowired IdentityGrpcService service;
    @Autowired MemberService memberService;
    @Autowired PasswordEncoder encoder;

    /** Collects what a gRPC method sends back. */
    static final class Capture<T> implements StreamObserver<T> {
        T value;
        Throwable error;
        @Override public void onNext(T v) { value = v; }
        @Override public void onError(Throwable t) { error = t; }
        @Override public void onCompleted() {}
        Status.Code code() { return error == null ? Status.Code.OK : Status.fromThrowable(error).getCode(); }
    }

    private static CallContext.Caller caller(String memberId, String... roles) {
        return new CallContext.Caller(memberId, Set.of(roles));
    }

    private <T> Capture<T> asCaller(CallContext.Caller caller, Consumer<StreamObserver<T>> call) {
        Capture<T> out = new Capture<>();
        Context.current().withValue(CallContext.CALLER, caller).run(() -> call.accept(out));
        return out;
    }

    private MemberEntity newMember(String kind, String name, String passwordHash, Set<String> roles) {
        return memberService.create(kind, name, kind.equals("bot") ? null : "grpc-test-" + UUID.randomUUID() + "@forge.local", passwordHash, roles);
    }

    private static final CallContext.Caller ADMIN = caller(UUID.randomUUID().toString(), "admin");

    @Test
    void onlyAdminsChangeRolesOrDeactivate() {
        MemberEntity target = newMember("human", "Target", null, Set.of("developer"));
        SetRolesRequest roles = SetRolesRequest.newBuilder().setMemberId(target.getId().toString()).addRoles(Role.ROLE_MENTOR).build();
        DeactivateMemberRequest off = DeactivateMemberRequest.newBuilder().setMemberId(target.getId().toString()).build();

        for (CallContext.Caller notAdmin : new CallContext.Caller[]{caller(UUID.randomUUID().toString(), "mentor"), caller(UUID.randomUUID().toString(), "developer")}) {
            assertEquals(Status.Code.PERMISSION_DENIED, this.<Member>asCaller(notAdmin, o -> service.setRoles(roles, o)).code());
            assertEquals(Status.Code.PERMISSION_DENIED, this.<Member>asCaller(notAdmin, o -> service.deactivateMember(off, o)).code());
        }
        assertEquals(Set.of("developer"), target.getRoles());
        assertTrue(target.isActive());
    }

    @Test
    void anAdminSetsRolesAndDeactivates() {
        MemberEntity target = newMember("human", "Target", null, Set.of("developer"));

        Capture<Member> changed = asCaller(ADMIN, o -> service.setRoles(SetRolesRequest.newBuilder()
                .setMemberId(target.getId().toString()).addRoles(Role.ROLE_MENTOR).addRoles(Role.ROLE_DEVELOPER).build(), o));
        assertEquals(Status.Code.OK, changed.code());
        assertEquals(java.util.List.of(Role.ROLE_MENTOR, Role.ROLE_DEVELOPER).size(), changed.value.getRolesCount());
        assertEquals(2, changed.value.getSummary().getVersion());

        Capture<Member> gone = asCaller(ADMIN, o -> service.deactivateMember(
                DeactivateMemberRequest.newBuilder().setMemberId(target.getId().toString()).build(), o));
        assertEquals(Status.Code.OK, gone.code());
        assertFalse(gone.value.getSummary().getActive());
        assertEquals(3, gone.value.getSummary().getVersion());
    }

    @Test
    void badRoleAndDeactivationRequestsGetTheRightStatus() {
        MemberEntity human = newMember("human", "Human", null, Set.of("developer"));
        MemberEntity bot = newMember("bot", "Agent", null, Set.of());
        MemberEntity gone = newMember("human", "Gone", null, Set.of("developer"));
        this.<Member>asCaller(ADMIN, o -> service.deactivateMember(DeactivateMemberRequest.newBuilder().setMemberId(gone.getId().toString()).build(), o));
        String ok = human.getId().toString();

        assertEquals(Status.Code.INVALID_ARGUMENT, this.<Member>asCaller(ADMIN, o -> service.setRoles(
                SetRolesRequest.newBuilder().setMemberId("nope").addRoles(Role.ROLE_MENTOR).build(), o)).code());
        assertEquals(Status.Code.INVALID_ARGUMENT, this.<Member>asCaller(ADMIN, o -> service.setRoles(
                SetRolesRequest.newBuilder().setMemberId(ok).addRoles(Role.ROLE_UNSPECIFIED).build(), o)).code());
        assertEquals(Status.Code.NOT_FOUND, this.<Member>asCaller(ADMIN, o -> service.setRoles(
                SetRolesRequest.newBuilder().setMemberId(UUID.randomUUID().toString()).addRoles(Role.ROLE_MENTOR).build(), o)).code());
        assertEquals(Status.Code.INVALID_ARGUMENT, this.<Member>asCaller(ADMIN, o -> service.setRoles(
                SetRolesRequest.newBuilder().setMemberId(bot.getId().toString()).addRoles(Role.ROLE_MENTOR).build(), o)).code());
        assertEquals(Status.Code.FAILED_PRECONDITION, this.<Member>asCaller(ADMIN, o -> service.setRoles(
                SetRolesRequest.newBuilder().setMemberId(gone.getId().toString()).addRoles(Role.ROLE_MENTOR).build(), o)).code());
        assertEquals(Status.Code.INVALID_ARGUMENT, this.<Member>asCaller(ADMIN, o -> service.deactivateMember(
                DeactivateMemberRequest.newBuilder().setMemberId("nope").build(), o)).code());
        assertEquals(Status.Code.NOT_FOUND, this.<Member>asCaller(ADMIN, o -> service.deactivateMember(
                DeactivateMemberRequest.newBuilder().setMemberId(UUID.randomUUID().toString()).build(), o)).code());
    }

    @Test
    void anyLoggedInMemberSearchesAndSeesNoEmail() {
        String tag = "Zq" + UUID.randomUUID().toString().replace("-", "").substring(0, 10);
        MemberEntity found = newMember("human", tag + " Findable", null, Set.of("mentor"));
        newMember("human", tag + " Other", null, Set.of("developer"));
        CallContext.Caller developer = caller(UUID.randomUUID().toString(), "developer");

        Capture<SearchMembersResponse> all = asCaller(developer, o -> service.searchMembers(
                SearchMembersRequest.newBuilder().setQuery(tag).build(), o));
        assertEquals(Status.Code.OK, all.code());
        assertEquals(2, all.value.getMembersCount());
        assertEquals(tag + " Findable", all.value.getMembers(0).getDisplayName());
        assertFalse(all.value.toString().contains("@forge.local"), "a summary never carries an email");

        Capture<SearchMembersResponse> mentors = asCaller(developer, o -> service.searchMembers(
                SearchMembersRequest.newBuilder().setQuery(tag).setRole(Role.ROLE_MENTOR).build(), o));
        assertEquals(1, mentors.value.getMembersCount());
        assertEquals(found.getId().toString(), mentors.value.getMembers(0).getId());
    }

    @Test
    void loginGivesARefreshTokenThatRotatesAndLogoutEndsIt() {
        MemberEntity member = newMember("human", "Session", encoder.encode("correct-password"), Set.of("mentor"));
        CallContext.Caller self = caller(member.getId().toString(), "mentor");

        Capture<Session> login = new Capture<>();
        service.login(LoginRequest.newBuilder().setEmail(member.getEmail()).setPassword("correct-password").build(), login);
        assertEquals(Status.Code.OK, login.code());
        String first = login.value.getRefreshToken();
        assertFalse(first.isEmpty());

        Capture<Session> refreshed = new Capture<>();
        service.refreshSession(RefreshSessionRequest.newBuilder().setRefreshToken(first).build(), refreshed);
        assertEquals(Status.Code.OK, refreshed.code());
        assertNotEquals(first, refreshed.value.getRefreshToken());
        assertEquals(member.getId().toString(), refreshed.value.getMember().getId());

        Capture<Session> reused = new Capture<>();
        service.refreshSession(RefreshSessionRequest.newBuilder().setRefreshToken(first).build(), reused);
        assertEquals(Status.Code.UNAUTHENTICATED, reused.code());

        String second = refreshed.value.getRefreshToken();
        assertEquals(Status.Code.INVALID_ARGUMENT, this.<com.google.protobuf.Empty>asCaller(self, o -> service.logout(
                LogoutRequest.newBuilder().setRefreshToken("never-issued").build(), o)).code());
        assertEquals(Status.Code.OK, this.<com.google.protobuf.Empty>asCaller(self, o -> service.logout(
                LogoutRequest.newBuilder().setRefreshToken(second).build(), o)).code());
        Capture<Session> afterLogout = new Capture<>();
        service.refreshSession(RefreshSessionRequest.newBuilder().setRefreshToken(second).build(), afterLogout);
        assertEquals(Status.Code.UNAUTHENTICATED, afterLogout.code());
        assertNull(afterLogout.value);
        assertNotNull(login.value.getAccessToken());
    }
}
