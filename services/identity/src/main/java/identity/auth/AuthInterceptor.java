package identity.auth;

import contracts.identity.IdentityServiceGrpc;
import identity.token.JwtService;
import io.grpc.Context;
import io.grpc.Contexts;
import io.grpc.Metadata;
import io.grpc.ServerCall;
import io.grpc.ServerCallHandler;
import io.grpc.ServerInterceptor;
import io.grpc.Status;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.stereotype.Component;

import java.util.Set;
import java.util.UUID;
import java.util.regex.Pattern;

@Component
public class AuthInterceptor implements ServerInterceptor {

    private static final Logger log = LoggerFactory.getLogger(AuthInterceptor.class);

    private static final Metadata.Key<String> AUTHORIZATION =
            Metadata.Key.of("authorization", Metadata.ASCII_STRING_MARSHALLER);
    private static final Metadata.Key<String> CORRELATION =
            Metadata.Key.of("x-correlation-id", Metadata.ASCII_STRING_MARSHALLER);

    // A caller-supplied id ends up in logs, so only accept a safe shape.
    private static final Pattern SAFE_ID = Pattern.compile("[A-Za-z0-9._-]{1,100}");

    /**
     * Calls that need no token: logging in, and the calls whose credential is in the request body.
     * ValidateToken and ValidatePersonalAccessToken are here until service-to-service
     * authentication is decided (design section 16); the token or PAT they receive is the secret.
     */
    private static final Set<String> PUBLIC_METHODS = Set.of(
            IdentityServiceGrpc.getExchangeChanneliCodeMethod().getFullMethodName(),
            IdentityServiceGrpc.getRegisterMethod().getFullMethodName(),
            IdentityServiceGrpc.getVerifyOtpMethod().getFullMethodName(),
            IdentityServiceGrpc.getLoginMethod().getFullMethodName(),
            IdentityServiceGrpc.getRefreshSessionMethod().getFullMethodName(),
            IdentityServiceGrpc.getGetSigningKeysMethod().getFullMethodName(),
            IdentityServiceGrpc.getValidateTokenMethod().getFullMethodName(),
            IdentityServiceGrpc.getValidatePersonalAccessTokenMethod().getFullMethodName());

    /**
     * What a scoped token (from a personal access token) may call here. Only the member lookup that
     * Tracker and Chat make with the caller's own token when their cache misses. Everything else in
     * Identity needs a normal login.
     */
    private static final Set<String> SCOPED_METHODS = Set.of(
            IdentityServiceGrpc.getGetMemberSummariesMethod().getFullMethodName());

    private final JwtService jwt;

    public AuthInterceptor(JwtService jwt) {
        this.jwt = jwt;
    }

    @Override
    public <ReqT, RespT> ServerCall.Listener<ReqT> interceptCall(
            ServerCall<ReqT, RespT> call, Metadata headers, ServerCallHandler<ReqT, RespT> next) {

        String correlationId = headers.get(CORRELATION);
        if (correlationId == null || !SAFE_ID.matcher(correlationId).matches()) {
            correlationId = UUID.randomUUID().toString();
        }
        Context context = Context.current().withValue(CallContext.CORRELATION_ID, correlationId);

        String method = call.getMethodDescriptor().getFullMethodName();
        if (!PUBLIC_METHODS.contains(method)) {
            String header = headers.get(AUTHORIZATION);
            if (header == null || !header.regionMatches(true, 0, "Bearer ", 0, 7)) {
                return reject(call, "missing bearer token", method, correlationId);
            }
            try {
                JwtService.VerifiedToken token = jwt.verify(header.substring(7).trim());
                if (token.scopes() != null && !SCOPED_METHODS.contains(method)) {
                    return forbid(call, method, correlationId);
                }
                context = context.withValue(CallContext.CALLER,
                        new CallContext.Caller(token.memberId(), token.roles(), token.scopes()));
            } catch (JwtService.InvalidTokenException e) {
                // The reason goes to the log only; the caller learns just that the token is no good.
                return reject(call, "invalid or expired token (" + e.getMessage() + ")", method, correlationId);
            }
        }
        return Contexts.interceptCall(context, call, headers, next);
    }

    private static <ReqT, RespT> ServerCall.Listener<ReqT> reject(
            ServerCall<ReqT, RespT> call, String logReason, String method, String correlationId) {
        log.warn("rejected {} correlation_id={}: {}", method, correlationId, logReason);
        String shown = logReason.startsWith("missing") ? "missing bearer token" : "invalid or expired token";
        call.close(Status.UNAUTHENTICATED.withDescription(shown), new Metadata());
        return new ServerCall.Listener<>() {};
    }

    private static <ReqT, RespT> ServerCall.Listener<ReqT> forbid(
            ServerCall<ReqT, RespT> call, String method, String correlationId) {
        log.warn("rejected {} correlation_id={}: a scoped token may not call this", method, correlationId);
        call.close(Status.PERMISSION_DENIED.withDescription("this token is limited to the task tools"), new Metadata());
        return new ServerCall.Listener<>() {};
    }
}
