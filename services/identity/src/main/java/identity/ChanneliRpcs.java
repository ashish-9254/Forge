package identity;

import com.google.protobuf.Timestamp;
import contracts.identity.ExchangeChanneliCodeRequest;
import contracts.identity.IdentityServiceGrpc;
import contracts.identity.Session;
import identity.auth.ChanneliLoginService;
import identity.auth.SessionService;
import identity.member.MemberService;
import io.grpc.StatusRuntimeException;
import io.grpc.stub.StreamObserver;
import org.springframework.beans.factory.annotation.Autowired;

/** The Channel i call. RegistrationRpcs extends this. */
abstract class ChanneliRpcs extends IdentityServiceGrpc.IdentityServiceImplBase {

    @Autowired
    private ChanneliLoginService channeli;

    /** Public: the one-time code is the credential. */
    @Override
    public void exchangeChanneliCode(ExchangeChanneliCodeRequest request, StreamObserver<Session> observer) {
        SessionService.Session session;
        try {
            session = channeli.login(request.getCode(), request.getRedirectUri());
        } catch (StatusRuntimeException e) {
            observer.onError(e);
            return;
        }
        var expires = session.accessToken().expiresAt();
        observer.onNext(Session.newBuilder()
                .setAccessToken(session.accessToken().token())
                .setRefreshToken(session.refreshToken())
                .setAccessExpiresAt(Timestamp.newBuilder().setSeconds(expires.getEpochSecond()))
                .setMember(MemberService.toSummary(session.member()))
                .build());
        observer.onCompleted();
    }
}
