package identity;

import com.google.protobuf.Empty;
import com.google.protobuf.Timestamp;
import contracts.identity.Claims;
import contracts.identity.CreateBotMemberRequest;
import contracts.identity.CreateBotMemberResponse;
import contracts.identity.CreatePatRequest;
import contracts.identity.CreatePatResponse;
import contracts.identity.DeactivateMemberRequest;
import contracts.identity.GetMemberRequest;
import contracts.identity.GetMemberSummariesRequest;
import contracts.identity.GetMemberSummariesResponse;
import contracts.identity.IdentityServiceGrpc;
import contracts.identity.ListPatResponse;
import contracts.identity.LoginRequest;
import contracts.identity.LogoutRequest;
import contracts.identity.Member;
import contracts.identity.PatClaims;
import contracts.identity.PatInfo;
import contracts.identity.RefreshSessionRequest;
import contracts.identity.RevokePatRequest;
import contracts.identity.Role;
import contracts.identity.SearchMembersRequest;
import contracts.identity.SearchMembersResponse;
import contracts.identity.Session;
import contracts.identity.SetRolesRequest;
import contracts.identity.SigningKey;
import contracts.identity.SigningKeys;
import contracts.identity.ValidatePatRequest;
import contracts.identity.ValidateTokenRequest;
import identity.auth.CallContext;
import identity.auth.LoginService;
import identity.auth.SessionService;
import identity.member.MemberAdminService;
import identity.member.MemberEntity;
import identity.member.MemberService;
import identity.token.PatService;
import identity.token.PersonalAccessTokenStore;
import identity.token.SigningKeyEntity;
import identity.token.SigningKeyService;
import identity.token.TokenValidationService;
import io.grpc.Status;
import io.grpc.StatusRuntimeException;
import io.grpc.stub.StreamObserver;
import org.springframework.stereotype.Component;

import java.time.Instant;
import java.util.LinkedHashSet;
import java.util.Optional;
import java.util.Set;
import java.util.UUID;

@Component
public class IdentityGrpcService extends IdentityServiceGrpc.IdentityServiceImplBase {

    private static final int MAX_SUMMARY_IDS = 200;

    private final LoginService loginService;
    private final SessionService sessions;
    private final SigningKeyService signingKeys;
    private final MemberService memberService;
    private final MemberAdminService memberAdmin;
    private final PatService pats;
    private final TokenValidationService tokenValidation;

    public IdentityGrpcService(LoginService loginService, SessionService sessions, SigningKeyService signingKeys,
                               MemberService memberService, MemberAdminService memberAdmin, PatService pats,
                               TokenValidationService tokenValidation) {
        this.loginService = loginService;
        this.sessions = sessions;
        this.signingKeys = signingKeys;
        this.memberService = memberService;
        this.memberAdmin = memberAdmin;
        this.pats = pats;
        this.tokenValidation = tokenValidation;
    }

    // Methods stay thin: check access, call a service, build the reply.
    // Anything not overridden returns UNIMPLEMENTED.

    @Override
    public void login(LoginRequest request, StreamObserver<Session> responseObserver) {
        try {
            LoginService.LoginResult result = loginService.login(request.getEmail(), request.getPassword());
            String refreshToken = sessions.newRefreshToken(result.member());
            responseObserver.onNext(Session.newBuilder()
                    .setAccessToken(result.accessToken().token())
                    .setRefreshToken(refreshToken)
                    .setAccessExpiresAt(toTimestamp(result.accessToken().expiresAt()))
                    .setMember(MemberService.toSummary(result.member()))
                    .build());
            responseObserver.onCompleted();
        } catch (LoginService.InvalidCredentialsException e) {
            responseObserver.onError(Status.UNAUTHENTICATED
                    .withDescription("invalid email or password").asRuntimeException());
        }
    }

    /** Public: the refresh token is the credential. It is used up, and a new one comes back with the session. */
    @Override
    public void refreshSession(RefreshSessionRequest request, StreamObserver<Session> responseObserver) {
        try {
            SessionService.Session session = sessions.refresh(request.getRefreshToken());
            responseObserver.onNext(Session.newBuilder()
                    .setAccessToken(session.accessToken().token())
                    .setRefreshToken(session.refreshToken())
                    .setAccessExpiresAt(toTimestamp(session.accessToken().expiresAt()))
                    .setMember(MemberService.toSummary(session.member()))
                    .build());
            responseObserver.onCompleted();
        } catch (SessionService.InvalidRefreshTokenException e) {
            responseObserver.onError(Status.UNAUTHENTICATED
                    .withDescription("invalid or expired refresh token").asRuntimeException());
        }
    }

    /** Any logged-in member, for their own refresh token. */
    @Override
    public void logout(LogoutRequest request, StreamObserver<Empty> responseObserver) {
        try {
            sessions.logout(CallContext.caller().memberId(), request.getRefreshToken());
            responseObserver.onNext(Empty.getDefaultInstance());
            responseObserver.onCompleted();
        } catch (SessionService.InvalidRefreshTokenException e) {
            responseObserver.onError(invalid("invalid refresh token"));
        }
    }

    /** Public: anyone may fetch the public keys. Includes retired keys so old tokens still verify. */
    @Override
    public void getSigningKeys(Empty request, StreamObserver<SigningKeys> responseObserver) {
        SigningKeys.Builder reply = SigningKeys.newBuilder();
        for (SigningKeyEntity key : signingKeys.allPublicKeys()) {
            reply.addKeys(SigningKey.newBuilder()
                    .setKid(key.getKid())
                    .setPublicKey(key.getPublicKey()));
        }
        responseObserver.onNext(reply.build());
        responseObserver.onCompleted();
    }

    /**
     * Public: the token in the request is the credential. A fallback for services that want the
     * member checked on the server: the member must be active, and the roles are the current ones.
     * A scoped token is refused here (use ValidatePersonalAccessToken).
     */
    @Override
    public void validateToken(ValidateTokenRequest request, StreamObserver<Claims> responseObserver) {
        try {
            TokenValidationService.Validated validated = tokenValidation.validate(request.getToken());
            Claims.Builder reply = Claims.newBuilder()
                    .setMemberId(validated.member().getId().toString())
                    .setExpiresAt(toTimestamp(validated.expiresAt()));
            for (String role : new java.util.TreeSet<>(validated.member().getRoles())) {
                reply.addRoles(roleProto(role));
            }
            responseObserver.onNext(reply.build());
            responseObserver.onCompleted();
        } catch (TokenValidationService.InvalidTokenException e) {
            responseObserver.onError(Status.UNAUTHENTICATED
                    .withDescription("invalid or expired token").asRuntimeException());
        }
    }

    /** The member themself, or a Mentor/Admin. Email and Channel i id only for the member or an Admin. */
    @Override
    public void getMember(GetMemberRequest request, StreamObserver<Member> responseObserver) {
        UUID id = parseUuid(request.getId());
        if (id == null) {
            responseObserver.onError(invalid("id must be a UUID"));
            return;
        }
        CallContext.Caller caller = CallContext.caller();
        boolean self = caller.memberId().equals(id.toString());
        if (!self && !caller.isMentorOrAdmin()) {
            // Checked before the lookup, so a Developer cannot probe which ids exist.
            responseObserver.onError(Status.PERMISSION_DENIED
                    .withDescription("not allowed to read this member").asRuntimeException());
            return;
        }
        Optional<MemberEntity> found = memberService.find(id);
        if (found.isEmpty()) {
            responseObserver.onError(Status.NOT_FOUND.withDescription("no such member").asRuntimeException());
            return;
        }
        responseObserver.onNext(MemberService.toMember(found.get(), self || caller.isAdmin()));
        responseObserver.onCompleted();
    }

    /** Any logged-in caller, scoped tokens included. Unknown ids are left out; deactivated members still resolve. */
    @Override
    public void getMemberSummaries(GetMemberSummariesRequest request,
                                   StreamObserver<GetMemberSummariesResponse> responseObserver) {
        if (request.getIdsCount() > MAX_SUMMARY_IDS) {
            responseObserver.onError(invalid("at most " + MAX_SUMMARY_IDS + " ids per call"));
            return;
        }
        Set<UUID> ids = new LinkedHashSet<>();
        for (String raw : request.getIdsList()) {
            UUID id = parseUuid(raw);
            if (id == null) {
                responseObserver.onError(invalid("every id must be a UUID"));
                return;
            }
            ids.add(id);
        }
        GetMemberSummariesResponse.Builder reply = GetMemberSummariesResponse.newBuilder();
        for (MemberEntity member : memberService.findAll(ids)) {
            reply.addMembers(MemberService.toSummary(member));
        }
        responseObserver.onNext(reply.build());
        responseObserver.onCompleted();
    }

    /** Any logged-in caller. Active human members only, summaries only, so no email is ever shown. */
    @Override
    public void searchMembers(SearchMembersRequest request, StreamObserver<SearchMembersResponse> responseObserver) {
        String role = request.getRole() == Role.ROLE_UNSPECIFIED ? null : roleName(request.getRole());
        if (request.getRole() != Role.ROLE_UNSPECIFIED && role == null) {
            responseObserver.onError(invalid("role must be admin, mentor or developer"));
            return;
        }
        SearchMembersResponse.Builder reply = SearchMembersResponse.newBuilder();
        for (MemberEntity member : memberAdmin.search(request.getQuery(), role, request.getLimit())) {
            reply.addMembers(MemberService.toSummary(member));
        }
        responseObserver.onNext(reply.build());
        responseObserver.onCompleted();
    }

    /** Admins only. Replaces the member's whole set of platform roles. */
    @Override
    public void setRoles(SetRolesRequest request, StreamObserver<Member> responseObserver) {
        if (!requireAdmin(responseObserver, "change roles")) return;
        UUID id = parseUuid(request.getMemberId());
        if (id == null) {
            responseObserver.onError(invalid("member_id must be a UUID"));
            return;
        }
        Set<String> roles = new LinkedHashSet<>();
        for (Role role : request.getRolesList()) {
            String name = roleName(role);
            if (name == null) {
                responseObserver.onError(invalid("every role must be admin, mentor or developer"));
                return;
            }
            roles.add(name);
        }
        try {
            responseObserver.onNext(MemberService.toMember(memberAdmin.setRoles(id, roles), true));
            responseObserver.onCompleted();
        } catch (RuntimeException e) {
            responseObserver.onError(toStatus(e));
        }
    }

    /** Admins only. A member who is already inactive is returned as they are. */
    @Override
    public void deactivateMember(DeactivateMemberRequest request, StreamObserver<Member> responseObserver) {
        if (!requireAdmin(responseObserver, "deactivate members")) return;
        UUID id = parseUuid(request.getMemberId());
        if (id == null) {
            responseObserver.onError(invalid("member_id must be a UUID"));
            return;
        }
        try {
            responseObserver.onNext(MemberService.toMember(memberAdmin.deactivate(id), true));
            responseObserver.onCompleted();
        } catch (RuntimeException e) {
            responseObserver.onError(toStatus(e));
        }
    }

    /** Mentors and Admins, with a normal login. The token is returned once, here. */
    @Override
    public void createPersonalAccessToken(CreatePatRequest request, StreamObserver<CreatePatResponse> responseObserver) {
        if (!requireMentorOrAdmin(responseObserver, "create personal access tokens")) return;
        try {
            PatService.Created created = pats.create(callerId(), request.getName(),
                    new LinkedHashSet<>(request.getScopesList()), request.getExpiresInDays());
            responseObserver.onNext(CreatePatResponse.newBuilder()
                    .setId(created.pat().id().toString()).setToken(created.token()).build());
            responseObserver.onCompleted();
        } catch (RuntimeException e) {
            responseObserver.onError(toStatus(e));
        }
    }

    /** Mentors and Admins: their own tokens only, newest first, without the secret. */
    @Override
    public void listPersonalAccessTokens(Empty request, StreamObserver<ListPatResponse> responseObserver) {
        if (!requireMentorOrAdmin(responseObserver, "manage personal access tokens")) return;
        ListPatResponse.Builder reply = ListPatResponse.newBuilder();
        for (PersonalAccessTokenStore.Pat pat : pats.list(callerId())) {
            PatInfo.Builder info = PatInfo.newBuilder()
                    .setId(pat.id().toString()).setName(pat.name())
                    .addAllScopes(new java.util.TreeSet<>(pat.scopes()))
                    .setExpiresAt(toTimestamp(pat.expiresAt()));
            if (pat.revokedAt() != null) info.setRevokedAt(toTimestamp(pat.revokedAt()));
            if (pat.lastUsedAt() != null) info.setLastUsedAt(toTimestamp(pat.lastUsedAt()));
            reply.addTokens(info);
        }
        responseObserver.onNext(reply.build());
        responseObserver.onCompleted();
    }

    /** Mentors and Admins, for their own tokens. Someone else's token looks like a missing one. */
    @Override
    public void revokePersonalAccessToken(RevokePatRequest request, StreamObserver<Empty> responseObserver) {
        if (!requireMentorOrAdmin(responseObserver, "manage personal access tokens")) return;
        UUID id = parseUuid(request.getId());
        if (id == null) {
            responseObserver.onError(invalid("id must be a UUID"));
            return;
        }
        try {
            pats.revoke(callerId(), id);
            responseObserver.onNext(Empty.getDefaultInstance());
            responseObserver.onCompleted();
        } catch (RuntimeException e) {
            responseObserver.onError(toStatus(e));
        }
    }

    /**
     * Public: the personal access token is the credential. Trades it for a short-lived signed token
     * that carries the owner's roles and the token's scopes. Every failure gets the same answer.
     */
    @Override
    public void validatePersonalAccessToken(ValidatePatRequest request, StreamObserver<PatClaims> responseObserver) {
        try {
            PatService.Exchange exchange = pats.exchange(request.getToken());
            PatClaims.Builder reply = PatClaims.newBuilder()
                    .setMemberId(exchange.member().getId().toString())
                    .addAllScopes(new java.util.TreeSet<>(exchange.scopes()))
                    .setAccessToken(exchange.accessToken().token())
                    .setAccessExpiresAt(toTimestamp(exchange.accessToken().expiresAt()));
            for (String role : new java.util.TreeSet<>(exchange.member().getRoles())) {
                reply.addRoles(roleProto(role));
            }
            responseObserver.onNext(reply.build());
            responseObserver.onCompleted();
        } catch (PatService.InvalidTokenException e) {
            responseObserver.onError(Status.UNAUTHENTICATED
                    .withDescription("invalid personal access token").asRuntimeException());
        }
    }

    /** Admins only. Makes an agent: a bot member with no roles, and its first token, shown once. */
    @Override
    public void createBotMember(CreateBotMemberRequest request, StreamObserver<CreateBotMemberResponse> responseObserver) {
        if (!requireAdmin(responseObserver, "create agents")) return;
        try {
            PatService.CreatedBot created = pats.createBot(request.getName(),
                    new LinkedHashSet<>(request.getScopesList()), request.getExpiresInDays());
            responseObserver.onNext(CreateBotMemberResponse.newBuilder()
                    .setMember(MemberService.toSummary(created.member()))
                    .setToken(created.token()).build());
            responseObserver.onCompleted();
        } catch (RuntimeException e) {
            responseObserver.onError(toStatus(e));
        }
    }

    private static UUID callerId() {
        return UUID.fromString(CallContext.caller().memberId());
    }

    private static boolean requireAdmin(StreamObserver<?> observer, String what) {
        if (CallContext.caller().isAdmin()) return true;
        observer.onError(Status.PERMISSION_DENIED.withDescription("only admins can " + what).asRuntimeException());
        return false;
    }

    private static boolean requireMentorOrAdmin(StreamObserver<?> observer, String what) {
        if (CallContext.caller().isMentorOrAdmin()) return true;
        observer.onError(Status.PERMISSION_DENIED.withDescription("only mentors and admins can " + what).asRuntimeException());
        return false;
    }

    private static StatusRuntimeException toStatus(RuntimeException e) {
        if (e instanceof MemberAdminService.NotFoundException || e instanceof PatService.NotFoundException) {
            return Status.NOT_FOUND.withDescription(e.getMessage()).asRuntimeException();
        }
        if (e instanceof MemberAdminService.InvalidException || e instanceof PatService.InvalidException) {
            return invalid(e.getMessage());
        }
        if (e instanceof MemberAdminService.RuleException) {
            return Status.FAILED_PRECONDITION.withDescription(e.getMessage()).asRuntimeException();
        }
        throw e;
    }

    /** Null for ROLE_UNSPECIFIED and for a role this build does not know. */
    private static String roleName(Role role) {
        return switch (role) {
            case ROLE_ADMIN -> "admin";
            case ROLE_MENTOR -> "mentor";
            case ROLE_DEVELOPER -> "developer";
            default -> null;
        };
    }

    private static Role roleProto(String role) {
        return switch (role) {
            case "admin" -> Role.ROLE_ADMIN;
            case "mentor" -> Role.ROLE_MENTOR;
            case "developer" -> Role.ROLE_DEVELOPER;
            default -> Role.ROLE_UNSPECIFIED;
        };
    }

    private static UUID parseUuid(String value) {
        try {
            return UUID.fromString(value);
        } catch (IllegalArgumentException e) {
            return null;
        }
    }

    private static StatusRuntimeException invalid(String message) {
        return Status.INVALID_ARGUMENT.withDescription(message).asRuntimeException();
    }

    private static Timestamp toTimestamp(Instant t) {
        return Timestamp.newBuilder().setSeconds(t.getEpochSecond()).setNanos(t.getNano()).build();
    }
}
