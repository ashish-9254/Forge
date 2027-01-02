package identity.auth;

import com.sun.net.httpserver.HttpServer;
import io.grpc.Status;
import io.grpc.StatusRuntimeException;
import org.junit.jupiter.api.AfterEach;
import org.junit.jupiter.api.BeforeEach;
import org.junit.jupiter.api.Test;

import java.io.IOException;
import java.net.InetSocketAddress;

import static org.junit.jupiter.api.Assertions.assertEquals;
import static org.junit.jupiter.api.Assertions.assertThrows;

// A stand-in Omniport on this machine. No Spring, no database.
class OmniportClientTest {

    private static final String REDIRECT = "http://localhost/callback";

    private HttpServer server;
    private int tokenStatus = 200;
    private OmniportClient client;

    @BeforeEach
    void start() throws IOException {
        server = HttpServer.create(new InetSocketAddress("127.0.0.1", 0), 0);
        answer("/open_auth/token/", () -> tokenStatus, "{\"access_token\":\"t\"}");
        answer("/open_auth/get_user_data/", () -> 200, """
                {"userId": 1234, "person": {"fullName": "Dhruv K"},
                 "contactInformation": {"instituteWebmailAddress": "XYZ@iitr.ac.in"}}""");
        server.start();
        client = new OmniportClient("http://127.0.0.1:" + server.getAddress().getPort(),
                "id", "secret", REDIRECT);
    }

    private void answer(String path, java.util.function.IntSupplier status, String body) {
        server.createContext(path, exchange -> {
            byte[] bytes = body.getBytes();
            exchange.sendResponseHeaders(status.getAsInt(), bytes.length);
            exchange.getResponseBody().write(bytes);
            exchange.close();
        });
    }

    @AfterEach
    void stop() {
        server.stop(0);
    }

    private Status.Code failure(String redirect) {
        return assertThrows(StatusRuntimeException.class, () -> client.fetch("code", redirect))
                .getStatus().getCode();
    }

    @Test
    void readsTheProfile() {
        assertEquals(new OmniportClient.Profile("1234", "Dhruv K", "xyz@iitr.ac.in"),
                client.fetch("code", REDIRECT));
    }

    @Test
    void mapsEachKindOfFailure() {
        assertEquals(Status.Code.INVALID_ARGUMENT, failure("http://evil.example/callback"));
        tokenStatus = 400;
        assertEquals(Status.Code.INVALID_ARGUMENT, failure(REDIRECT));
        tokenStatus = 429;
        assertEquals(Status.Code.RESOURCE_EXHAUSTED, failure(REDIRECT));
        tokenStatus = 500;
        assertEquals(Status.Code.UNAVAILABLE, failure(REDIRECT));
    }
}
