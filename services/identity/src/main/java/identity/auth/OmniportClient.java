package identity.auth;

import com.google.protobuf.Struct;
import com.google.protobuf.Value;
import com.google.protobuf.util.JsonFormat;
import io.grpc.Status;
import org.springframework.stereotype.Component;

import java.io.IOException;
import java.net.URI;
import java.net.URLEncoder;
import java.net.http.HttpClient;
import java.net.http.HttpRequest;
import java.net.http.HttpResponse;
import java.nio.charset.StandardCharsets;
import java.time.Duration;
import java.util.Locale;
import java.util.Map;
import java.util.stream.Collectors;

/** The two server-side calls of Omniport OAuth2. Its tokens are used once and thrown away. */
@Component
public class OmniportClient {

    public record Profile(String userId, String name, String email) {}

    private static final Duration TIMEOUT = Duration.ofSeconds(5);

    private final HttpClient http = HttpClient.newBuilder().connectTimeout(TIMEOUT).build();
    private final String base;
    private final String clientId;
    private final String clientSecret;
    private final String redirectUri;

    public OmniportClient(
            @org.springframework.beans.factory.annotation.Value("${channeli.base-url}") String base,
            @org.springframework.beans.factory.annotation.Value("${channeli.client-id}") String clientId,
            @org.springframework.beans.factory.annotation.Value("${channeli.client-secret}") String clientSecret,
            @org.springframework.beans.factory.annotation.Value("${channeli.redirect-uri}") String redirectUri) {
        this.base = base;
        this.clientId = clientId;
        this.clientSecret = clientSecret;
        this.redirectUri = redirectUri;
    }

    public Profile fetch(String code, String redirect) {
        if (clientId.isBlank() || clientSecret.isBlank()) {
            throw Status.FAILED_PRECONDITION.withDescription("Channel i sign-in is not configured")
                    .asRuntimeException();
        }
        if (code.isBlank() || !redirectUri.equals(redirect)) throw refused();

        String form = Map.of("client_id", clientId, "client_secret", clientSecret,
                        "grant_type", "authorization_code", "redirect_uri", redirectUri, "code", code)
                .entrySet().stream()
                .map(e -> e.getKey() + "=" + URLEncoder.encode(e.getValue(), StandardCharsets.UTF_8))
                .collect(Collectors.joining("&"));
        Struct tokens = send(HttpRequest.newBuilder(URI.create(base + "/open_auth/token/"))
                .header("Content-Type", "application/x-www-form-urlencoded")
                .POST(HttpRequest.BodyPublishers.ofString(form)));
        String access = get(tokens, "access_token").getStringValue();
        if (access.isEmpty()) throw unavailable();

        Struct user = send(HttpRequest.newBuilder(URI.create(base + "/open_auth/get_user_data/"))
                .header("Authorization", "Bearer " + access).GET());
        return profile(user);
    }

    private static Profile profile(Struct user) {
        Value id = get(user, "userId");
        String userId = id.hasNumberValue() ? Long.toString((long) id.getNumberValue()) : id.getStringValue();
        if (userId.isBlank()) throw unavailable();

        Struct person = get(user, "person").getStructValue();
        String name = get(person, "fullName").getStringValue().strip();
        if (name.isEmpty()) name = get(person, "shortName").getStringValue().strip();
        if (name.isEmpty()) name = get(user, "username").getStringValue().strip();
        if (name.isEmpty()) name = "Channel i user";
        if (name.length() > 80) name = name.substring(0, 80);

        Struct contact = get(user, "contactInformation").getStructValue();
        String email = get(contact, "instituteWebmailAddress").getStringValue().trim().toLowerCase(Locale.ROOT);
        return new Profile(userId, name, email.contains("@") ? email : null);
    }

    private static Value get(Struct struct, String field) {
        return struct.getFieldsOrDefault(field, Value.getDefaultInstance());
    }

    private Struct send(HttpRequest.Builder request) {
        try {
            HttpResponse<String> reply = http.send(request.timeout(TIMEOUT).build(),
                    HttpResponse.BodyHandlers.ofString());
            int status = reply.statusCode();
            if (status == 200) {
                Struct.Builder body = Struct.newBuilder();
                JsonFormat.parser().merge(reply.body(), body);
                return body.build();
            }
            if (status == 429) {
                String wait = reply.headers().firstValue("Retry-After").orElse("a few");
                throw Status.RESOURCE_EXHAUSTED
                        .withDescription("Channel i is busy, try again in " + wait + " seconds")
                        .asRuntimeException();
            }
            if (status == 400 || status == 401) throw refused();
            if (status == 403 || status == 404) {
                throw Status.FAILED_PRECONDITION
                        .withDescription("the Channel i application is not approved, or its client id is wrong")
                        .asRuntimeException();
            }
            throw unavailable();
        } catch (IOException e) {
            throw unavailable();
        } catch (InterruptedException e) {
            Thread.currentThread().interrupt();
            throw unavailable();
        }
    }

    private static RuntimeException refused() {
        return Status.INVALID_ARGUMENT.withDescription("Channel i sign-in failed, start again")
                .asRuntimeException();
    }

    private static RuntimeException unavailable() {
        return Status.UNAVAILABLE.withDescription("Channel i did not answer properly").asRuntimeException();
    }
}
