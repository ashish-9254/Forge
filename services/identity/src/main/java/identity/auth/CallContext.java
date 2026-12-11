package identity.auth;

import io.grpc.Context;

import java.util.Set;

/** Values the interceptor attaches to every call. Read them from inside a gRPC method. */
public final class CallContext {

    private CallContext() {}

    public static final Context.Key<Caller> CALLER = Context.key("caller");
    public static final Context.Key<String> CORRELATION_ID = Context.key("correlation-id");

    /** Who is calling, taken from a verified token. Null on public calls. */
    public record Caller(String memberId, Set<String> roles) {
        public boolean isAdmin() { return roles.contains("admin"); }
        public boolean isMentorOrAdmin() { return roles.contains("mentor") || roles.contains("admin"); }
    }

    public static Caller caller() { return CALLER.get(); }

    public static String correlationId() { return CORRELATION_ID.get(); }
}