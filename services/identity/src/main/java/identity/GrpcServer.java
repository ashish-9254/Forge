package identity;

import io.grpc.Server;
import io.grpc.ServerBuilder;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.context.SmartLifecycle;
import org.springframework.stereotype.Component;

import java.io.IOException;
import java.util.concurrent.TimeUnit;
import identity.auth.AuthInterceptor;

@Component
public class GrpcServer implements SmartLifecycle {

    private static final Logger log = LoggerFactory.getLogger(GrpcServer.class);

    private final Server server;
    private final int port;
    private boolean running = false;

    public GrpcServer(IdentityGrpcService service, AuthInterceptor auth, @Value("${grpc.port}") int port) {
        this.port = port;
        this.server = ServerBuilder.forPort(port).intercept(auth).addService(service).build();
    }

    @Override
    public void start() {
        try {
            server.start();
        } catch (IOException e) {
            throw new IllegalStateException("gRPC server failed to start on port " + port, e);
        }
        running = true;
        log.info("gRPC server listening on port {}", port);
    }

    @Override
    public void stop() {
        server.shutdown();
        try {
            server.awaitTermination(5, TimeUnit.SECONDS);
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
        }
        running = false;
        log.info("gRPC server stopped");
    }

    @Override
    public boolean isRunning() {
        return running;
    }
}