package auth

import (
	"context"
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

// A caller-supplied id ends up in logs, so only a safe shape is accepted.
var safeID = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)

// UnaryInterceptor rejects calls without a valid bearer token, and attaches the caller
// and a correlation id to the context of those that have one. Every Tracker call needs a token.
func UnaryInterceptor(v *Verifier) grpc.UnaryServerInterceptor {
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
