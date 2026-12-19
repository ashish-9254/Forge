package auth

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"log/slog"
	"regexp"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type ctxKey int

const (
	callerKey ctxKey = iota
	correlationKey
	gatewayKey
)

// The Gateway makes exactly one call on its own account: it forwards GitHub webhooks. It proves
// who it is with a shared secret instead of a login token. This is a stopgap until
// service-to-service authentication is decided.
const (
	gatewayMethod       = "/tracker.TrackerService/RecordGithubEvent"
	gatewaySecretHeader = "x-gateway-secret"
)

// CallerFrom returns the verified caller of the request being served.
func CallerFrom(ctx context.Context) (Caller, bool) {
	c, ok := ctx.Value(callerKey).(Caller)
	return c, ok
}

// CorrelationID returns the id that ties this request to the others it belongs to.
func CorrelationID(ctx context.Context) string {
	id, _ := ctx.Value(correlationKey).(string)
	return id
}

// IsGateway says whether the request being served was made by the Gateway, with its secret.
func IsGateway(ctx context.Context) bool {
	ok, _ := ctx.Value(gatewayKey).(bool)
	return ok
}

// A caller-supplied id ends up in logs, so only a safe shape is accepted.
var safeID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// UnaryInterceptor rejects calls without a valid bearer token, and attaches the caller
// and a correlation id to the context of those that have one. Every Tracker call needs a token,
// except the Gateway's webhook call, which needs the gateway secret and accepts no token.
func UnaryInterceptor(v *Verifier, gatewaySecret string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		md, _ := metadata.FromIncomingContext(ctx)
		md = md.Copy()

		corrID := first(md, "x-correlation-id")
		if !safeID.MatchString(corrID) {
			corrID = uuid.NewString()
		}
		// Write the final id back into the request metadata, so calls this request makes
		// to other services (such as Identity) carry it too.
		md.Set("x-correlation-id", corrID)
		ctx = metadata.NewIncomingContext(ctx, md)
		ctx = context.WithValue(ctx, correlationKey, corrID)

		if info.FullMethod == gatewayMethod {
			if err := checkGatewaySecret(first(md, gatewaySecretHeader), gatewaySecret); err != nil {
				return nil, reject(info.FullMethod, corrID, codes.Unauthenticated, "invalid gateway credentials", err.Error())
			}
			return handler(context.WithValue(ctx, gatewayKey, true), req)
		}

		raw, ok := bearerToken(first(md, "authorization"))
		if !ok {
			return nil, reject(info.FullMethod, corrID, codes.Unauthenticated, "missing bearer token", "no bearer token")
		}
		caller, err := v.Verify(ctx, raw)
		switch {
		case errors.Is(err, ErrKeysUnavailable):
			return nil, reject(info.FullMethod, corrID, codes.Unavailable, "cannot verify tokens right now", err.Error())
		case err != nil:
			// The reason goes to the log only; the caller learns just that the token is no good.
			return nil, reject(info.FullMethod, corrID, codes.Unauthenticated, "invalid or expired token", err.Error())
		}
		return handler(context.WithValue(ctx, callerKey, caller), req)
	}
}

// checkGatewaySecret compares in constant time. With no secret configured, nothing passes.
func checkGatewaySecret(given, configured string) error {
	if configured == "" {
		return errors.New("GATEWAY_SECRET is not set, so gateway calls are refused")
	}
	a, b := sha256.Sum256([]byte(given)), sha256.Sum256([]byte(configured))
	if subtle.ConstantTimeCompare(a[:], b[:]) != 1 {
		return errors.New("wrong gateway secret")
	}
	return nil
}

func reject(method, corrID string, code codes.Code, shown, reason string) error {
	slog.Warn("rejected call", "method", method, "correlation_id", corrID, "reason", reason)
	return status.Error(code, shown)
}

func first(md metadata.MD, key string) string {
	if v := md.Get(key); len(v) > 0 {
		return v[0]
	}
	return ""
}

func bearerToken(header string) (string, bool) {
	const prefix = "bearer "
	if len(header) <= len(prefix) || !strings.EqualFold(header[:len(prefix)], prefix) {
		return "", false
	}
	token := strings.TrimSpace(header[len(prefix):])
	return token, token != ""
}

// WithCaller returns a context carrying the given caller and correlation id, the way the
// interceptor sets them. It lets tests exercise calls without making tokens.
func WithCaller(ctx context.Context, c Caller, correlationID string) context.Context {
	ctx = context.WithValue(ctx, callerKey, c)
	return context.WithValue(ctx, correlationKey, correlationID)
}

// WithGateway returns a context marked as a call from the Gateway, the way the interceptor sets
// it. It lets tests exercise the webhook call without the secret.
func WithGateway(ctx context.Context, correlationID string) context.Context {
	ctx = context.WithValue(ctx, gatewayKey, true)
	return context.WithValue(ctx, correlationKey, correlationID)
}
