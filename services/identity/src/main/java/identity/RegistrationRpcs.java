package identity;

import com.google.protobuf.Timestamp;
import contracts.identity.AddEmailPasswordRequest;
import contracts.identity.IdentityServiceGrpc;
import contracts.identity.RegisterRequest;
import contracts.identity.RegisterResponse;
import contracts.identity.Session;
import contracts.identity.VerifyOtpRequest;
import identity.auth.CallContext;
import identity.auth.RegistrationService;
import identity.auth.SessionService;
import identity.member.MemberService;
import io.grpc.Status;
import io.grpc.stub.StreamObserver;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Autowired;

import java.time.Instant;
import java.util.UUID;
import java.util.function.Supplier;

/** The three email account calls. IdentityGrpcService extends this and has the rest. */
abstract class RegistrationRpcs extends IdentityServiceGrpc.IdentityServiceImplBase {

    private static final Logger log = LoggerFactory.getLogger(RegistrationRpcs.class);

    @Autowired
    private RegistrationService registration;

    /** Public. Sends a code to the address. */
    @Override
    public void register(RegisterRequest request, StreamObserver<RegisterResponse> observer) {
        answer(observer, () -> codeSent(registration.register(
                request.getEmail(), request.getPassword(), request.getDisplayName())));
    }

    /** Public: the code and the password are the credential. */
    @Override
    public void verifyOtp(VerifyOtpRequest request, StreamObserver<Session> observer) {
        answer(observer, () -> {
            SessionService.Session session = registration.verify(
                    request.getEmail(), request.getOtp(), request.getPassword());
            return Session.newBuilder()
                    .setAccessToken(session.accessToken().token())
                    .setRefreshToken(session.refreshToken())
                    .setAccessExpiresAt(timestamp(session.accessToken().expiresAt()))
                    .setMember(MemberService.toSummary(session.member()))
                    .build();
        });
    }

    /** A logged-in member with no email login, for themself. */
    @Override
    public void addEmailPassword(AddEmailPasswordRequest request, StreamObserver<RegisterResponse> observer) {
        UUID caller = UUID.fromString(CallContext.caller().memberId());
        answer(observer, () -> codeSent(registration.addEmail(caller, request.getEmail(), request.getPassword())));
    }

    private static <T> void answer(StreamObserver<T> observer, Supplier<T> work) {
        T reply;
        try {
            reply = work.get();
        } catch (RegistrationService.InvalidException | RegistrationService.InvalidCodeException e) {
            observer.onError(Status.INVALID_ARGUMENT.withDescription(e.getMessage()).asRuntimeException());
            return;
        } catch (RegistrationService.RuleException e) {
            observer.onError(Status.FAILED_PRECONDITION.withDescription(e.getMessage()).asRuntimeException());
            return;
        } catch (RegistrationService.TooManyException e) {
            observer.onError(Status.RESOURCE_EXHAUSTED.withDescription(e.getMessage()).asRuntimeException());
            return;
        } catch (RegistrationService.MailFailedException e) {
            log.error("mail failed correlation_id={}", CallContext.correlationId(), e);
            observer.onError(Status.UNAVAILABLE.withDescription(e.getMessage()).asRuntimeException());
            return;
        }
        observer.onNext(reply);
        observer.onCompleted();
    }

    private static RegisterResponse codeSent(Instant expiresAt) {
        return RegisterResponse.newBuilder().setOtpExpiresAt(timestamp(expiresAt)).build();
    }

    private static Timestamp timestamp(Instant t) {
        return Timestamp.newBuilder().setSeconds(t.getEpochSecond()).setNanos(t.getNano()).build();
    }
}
