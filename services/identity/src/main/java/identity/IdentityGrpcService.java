package identity;

import contracts.identity.IdentityServiceGrpc;
import org.springframework.stereotype.Component;

@Component
public class IdentityGrpcService extends IdentityServiceGrpc.IdentityServiceImplBase {
    // RPCs get added one at a time. Anything not overridden returns UNIMPLEMENTED.
}