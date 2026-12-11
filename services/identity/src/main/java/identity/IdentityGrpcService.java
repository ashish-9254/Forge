package identity;

import com.google.protobuf.Empty;
import com.google.protobuf.Timestamp;
import contracts.identity.GetMemberRequest;
import contracts.identity.GetMemberSummariesRequest;
import contracts.identity.GetMemberSummariesResponse;
import contracts.identity.IdentityServiceGrpc;
import contracts.identity.LoginRequest;
import contracts.identity.Member;
import contracts.identity.Session;
import contracts.identity.SigningKey;
import contracts.identity.SigningKeys;
import identity.auth.CallContext;
import identity.auth.LoginService;
import identity.member.MemberEntity;
import identity.member.MemberService;
import identity.token.SigningKeyEntity;
import identity.token.SigningKeyService;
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
    private final SigningKeyService signingKeys;
    private final MemberService memberService;

    public IdentityGrpcService(LoginService loginService, SigningKeyService signingKeys,
                               MemberService memberService) {
        this.loginService = loginService;
        this.signingKeys = signingKeys;
        this.memberService = memberService;
    }

    // Methods stay thin: check access, call a service, build the reply.
    // Anything not overridden returns UNIMPLEMENTED.

    @Override
    public void login(LoginRequest request, StreamObserver<Session> responseObserver) {
        try {
            LoginService.LoginResult result = loginService.login(request.getEmail(), request.getPassword());
            responseObserver.onNext(Session.newBuilder()
                    .setAccessToken(result.accessToken().token())
                    .setAccessExpiresAt(toTimestamp(result.accessToken().expiresAt()))
                    .setMember(MemberService.toSummary(result.member()))
                    .build());
            responseObserver.onCompleted();
        } catch (LoginService.InvalidCredentialsException e) {
            responseObserver.onError(Status.UNAUTHENTICATED
                    .withDescription("invalid email or password").asRuntimeException());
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

    /** Any logged-in caller. Unknown ids are left out; deactivated members still resolve (active = false). */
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