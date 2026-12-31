package identity;

import identity.auth.AuthInterceptor;
import org.junit.jupiter.api.Test;
import org.springframework.beans.factory.annotation.Autowired;
import org.springframework.boot.test.context.SpringBootTest;

import static org.junit.jupiter.api.Assertions.assertFalse;
import static org.junit.jupiter.api.Assertions.assertTrue;

@SpringBootTest(properties = "grpc.port=0")
class GrpcServerTest {

    @Autowired IdentityGrpcService service;
    @Autowired AuthInterceptor auth;

    @Test
    void theServerStartsAgainAfterStopping() {
        GrpcServer server = new GrpcServer(service, auth, 0);
        server.start();
        server.stop();
        assertFalse(server.isRunning());

        server.start();
        assertTrue(server.isRunning());
        server.stop();
    }
}
