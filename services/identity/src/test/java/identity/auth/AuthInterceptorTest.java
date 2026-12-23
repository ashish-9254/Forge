package identity.auth;

import contracts.identity.GetMemberSummariesRequest;
import contracts.identity.GetMemberSummariesResponse;
import contracts.identity.IdentityServiceGrpc;
import contracts.identity.LoginRequest;
import contracts.identity.Member;
import contracts.identity.SetRolesRequest;
import contracts.identity.Session;
import identity.token.JwtService;
import io.grpc.Metadata;
import io.grpc.MethodDescriptor;
import io.grpc.ServerCall;
import io.grpc.ServerCallHandler;
import io.grpc.Status;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;

import java.util.Set;
import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertNull;
import static org.junit.jupiter.api.Assertions.assertTrue;

@SpringBootTest(properties = "grpc.port=0")
class AuthInterceptorTest {

    @Autowired AuthInterceptor interceptor;
    @Autowired JwtService jwt;

    /** A call that remembers how it was closed. */
    static final class FakeCall<Req, Resp> extends ServerCall<Req, Resp> {
        private final MethodDescriptor<Req, Resp> method;
        Status closed;
        FakeCall(MethodDescriptor<Req, Resp> method) { this.method = method; }
        @Override public void request(int n) {}
        @Override public void sendHeaders(Metadata headers) {}
        @Override public void sendMessage(Resp message) {}
        @Override public void close(Status status, Metadata trailers) { closed = status; }
        @Override public boolean isCancelled() { return false; }
        @Override public MethodDescriptor<Req, Resp> getMethodDescriptor() { return method; }
    }

    /** What the handler behind the interceptor saw, if it was reached at all. */
    static final class Reached<Req, Resp> implements ServerCallHandler<Req, Resp> {
        boolean reached;
        CallContext.Caller caller;
        @Override
        public ServerCall.Listener<Req> startCall(ServerCall<Req, Resp> call, Metadata headers) {
            reached = true;
            caller = CallContext.CALLER.get();
            return new ServerCall.Listener<>() {};
        }
    }

    private static Metadata bearer(String token) {
        Metadata headers = new Metadata();
        headers.put(Metadata.Key.of("authorization", Metadata.ASCII_STRING_MARSHALLER), "Bearer " + token);
        return headers;
    }

    @Test
    void aScopedTokenReachesOnlyTheMemberSummaryLookup() {
        UUID id = UUID.randomUUID();
        String scoped = jwt.issue(id, Set.of("mentor"), Set.of("tasks:read"), java.time.Duration.ofMinutes(5)).token();

        FakeCall<SetRolesRequest, Member> blocked = new FakeCall<>(IdentityServiceGrpc.getSetRolesMethod());
        Reached<SetRolesRequest, Member> blockedHandler = new Reached<>();
        interceptor.interceptCall(blocked, bearer(scoped), blockedHandler);
        assertFalse(blockedHandler.reached);
        assertEquals(Status.Code.PERMISSION_DENIED, blocked.closed.getCode());
        assertEquals("this token is limited to the task tools", blocked.closed.getDescription());

        FakeCall<GetMemberSummariesRequest, GetMemberSummariesResponse> allowed = new FakeCall<>(IdentityServiceGrpc.getGetMemberSummariesMethod());
        Reached<GetMemberSummariesRequest, GetMemberSummariesResponse> allowedHandler = new Reached<>();
        interceptor.interceptCall(allowed, bearer(scoped), allowedHandler);
        assertTrue(allowedHandler.reached);
        assertEquals(id.toString(), allowedHandler.caller.memberId());
        assertEquals(Set.of("tasks:read"), allowedHandler.caller.scopes());
        assertTrue(allowedHandler.caller.isScoped());
    }

    @Test
    void aNormalLoginTokenIsNotScopedAndReachesAdminCalls() {
        String login = jwt.issue(UUID.randomUUID(), Set.of("admin")).token();

        FakeCall<SetRolesRequest, Member> call = new FakeCall<>(IdentityServiceGrpc.getSetRolesMethod());
        Reached<SetRolesRequest, Member> handler = new Reached<>();
        interceptor.interceptCall(call, bearer(login), handler);

        assertTrue(handler.reached);
        assertNull(handler.caller.scopes());
        assertFalse(handler.caller.isScoped());
        assertTrue(handler.caller.isAdmin());
    }

    @Test
    void publicCallsNeedNoTokenAndOtherCallsNeedOne() {
        FakeCall<LoginRequest, Session> login = new FakeCall<>(IdentityServiceGrpc.getLoginMethod());
        Reached<LoginRequest, Session> loginHandler = new Reached<>();
        interceptor.interceptCall(login, new Metadata(), loginHandler);
        assertTrue(loginHandler.reached);

        FakeCall<SetRolesRequest, Member> roles = new FakeCall<>(IdentityServiceGrpc.getSetRolesMethod());
        Reached<SetRolesRequest, Member> rolesHandler = new Reached<>();
        interceptor.interceptCall(roles, new Metadata(), rolesHandler);
        assertFalse(rolesHandler.reached);
        assertEquals(Status.Code.UNAUTHENTICATED, roles.closed.getCode());
    }
}
