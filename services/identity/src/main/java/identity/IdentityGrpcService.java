package identity;

import com.google.protobuf.Empty;
import com.google.protobuf.Timestamp;
import contracts.identity.IdentityServiceGrpc;
import contracts.identity.LoginRequest;
import contracts.identity.Session;
import contracts.identity.SigningKey;
import contracts.identity.SigningKeys;
import identity.auth.LoginService;
import identity.member.MemberService;
import identity.token.SigningKeyEntity;
import identity.token.SigningKeyService;
import io.grpc.Status;
import io.grpc.stub.StreamObserver;
import org.springframework.stereotype.Component;

import java.time.Instant;

@Component
public class IdentityGrpcService extends IdentityServiceGrpc.IdentityServiceImplBase {

    private final LoginService loginService;
    private final SigningKeyService signingKeys;

    public IdentityGrpcService(LoginService loginService, SigningKeyService signingKeys) {
        this.loginService = loginService;
        this.signingKeys = signingKeys;
    }

    // Methods stay thin: call a service, build the reply. Anything not overridden returns UNIMPLEMENTED.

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

    private static Timestamp toTimestamp(Instant t) {
        return Timestamp.newBuilder().setSeconds(t.getEpochSecond()).setNanos(t.getNano()).build();
    }
}