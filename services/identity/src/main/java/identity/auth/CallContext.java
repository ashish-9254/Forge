package identity.auth;

import io.grpc.Context;

import java.util.Set;

/** Values the interceptor attaches to every call. Read them from inside a gRPC method. */
public final class CallContext {

    private CallContext() {}

    public static final Context.Key<Caller> CALLER = Context.key("caller");
    public static final Context.Key<String> CORRELATION_ID = Context.key("correlation-id");

    /**
     * Who is calling, taken from a verified token. Null on public calls. scopes is null for a normal
     * login; a token from a personal-access-token exchange lists the scopes it is limited to.
     */
    public record Caller(String memberId, Set<String> roles, Set<String> scopes) {
        public Caller(String memberId, Set<String> roles) {
            this(memberId, roles, null);
        }

        public boolean isAdmin() { return roles.contains("admin"); }
        public boolean isMentorOrAdmin() { return roles.contains("mentor") || roles.contains("admin"); }
        public boolean isScoped() { return scopes != null; }
    }

    public static Caller caller() { return CALLER.get(); }

    public static String correlationId() { return CORRELATION_ID.get(); }
}
