package identity.token;

import com.nimbusds.jose.JOSEException;
import com.nimbusds.jose.JOSEObjectType;
import com.nimbusds.jose.JWSAlgorithm;
import com.nimbusds.jose.JWSHeader;
import com.nimbusds.jose.crypto.RSASSASigner;
import com.nimbusds.jose.crypto.RSASSAVerifier;
import com.nimbusds.jwt.JWTClaimsSet;
import com.nimbusds.jwt.SignedJWT;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;

import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.interfaces.RSAPublicKey;
import java.security.spec.X509EncodedKeySpec;
import java.text.ParseException;
import java.time.Duration;
import java.time.Instant;
import java.time.temporal.ChronoUnit;
import java.util.Base64;
import java.util.Date;
import java.util.List;
import java.util.Map;
import java.util.Set;
import java.util.TreeSet;
import java.util.UUID;
import java.util.concurrent.ConcurrentHashMap;

/** Signs access tokens with the active key and verifies tokens signed by any known key. */
@Service
public class JwtService {

    private static final String ISSUER = "forge-identity";

    public record IssuedToken(String token, Instant expiresAt) {}

    /** scopes is null for a normal login token (no scope limit) and lists what a personal-access-token exchange may do. */
    public record VerifiedToken(String memberId, Set<String> roles, Set<String> scopes, Instant expiresAt) {
        public VerifiedToken(String memberId, Set<String> roles, Instant expiresAt) {
            this(memberId, roles, null, expiresAt);
        }
    }

    public static class InvalidTokenException extends RuntimeException {
        public InvalidTokenException(String reason) { super(reason); }
    }

    private final SigningKeyService keys;
    private final Duration accessTtl;
    private final Map<String, RSAPublicKey> publicKeys = new ConcurrentHashMap<>();

    public JwtService(SigningKeyService keys, @Value("${token.access-ttl-minutes}") long accessTtlMinutes) {
        this.keys = keys;
        this.accessTtl = Duration.ofMinutes(accessTtlMinutes);
    }

    public IssuedToken issue(UUID memberId, Set<String> roles) {
        return issue(memberId, roles, accessTtl);
    }

    /** The ttl overload exists so tests can create an already-expired token. */
    public IssuedToken issue(UUID memberId, Set<String> roles, Duration ttl) {
        return issue(memberId, roles, null, ttl);
    }

    /** A token that carries a scopes claim is limited to those scopes. Pass null for a normal login token. */
    public IssuedToken issue(UUID memberId, Set<String> roles, Set<String> scopes, Duration ttl) {
        Instant now = Instant.now().truncatedTo(ChronoUnit.SECONDS);
        Instant expires = now.plus(ttl);
        try {
            JWSHeader header = new JWSHeader.Builder(JWSAlgorithm.RS256)
                    .keyID(keys.activeKid())
                    .type(JOSEObjectType.JWT)
                    .build();
            JWTClaimsSet.Builder claims = new JWTClaimsSet.Builder()
                    .issuer(ISSUER)
                    .subject(memberId.toString())
                    .claim("roles", List.copyOf(new TreeSet<>(roles)))
                    .issueTime(Date.from(now))
                    .expirationTime(Date.from(expires));
            if (scopes != null) {
                claims.claim("scopes", List.copyOf(new TreeSet<>(scopes)));
            }
            SignedJWT jwt = new SignedJWT(header, claims.build());
            jwt.sign(new RSASSASigner(keys.activePrivateKey()));
            return new IssuedToken(jwt.serialize(), expires);
        } catch (JOSEException e) {
            throw new IllegalStateException("could not sign token", e);
        }
    }

    /** Throws InvalidTokenException for anything wrong: format, algorithm, key, signature, issuer or expiry. */
    public VerifiedToken verify(String token) {
        try {
            SignedJWT jwt = SignedJWT.parse(token);
            if (!JWSAlgorithm.RS256.equals(jwt.getHeader().getAlgorithm())) {
                throw new InvalidTokenException("unexpected algorithm");
            }
            RSAPublicKey key = publicKey(jwt.getHeader().getKeyID());
            if (key == null) {
                throw new InvalidTokenException("unknown key id");
            }
            if (!jwt.verify(new RSASSAVerifier(key))) {
                throw new InvalidTokenException("bad signature");
            }
            JWTClaimsSet claims = jwt.getJWTClaimsSet();
            if (!ISSUER.equals(claims.getIssuer())) {
                throw new InvalidTokenException("wrong issuer");
            }
            Date exp = claims.getExpirationTime();
            if (exp == null || exp.toInstant().isBefore(Instant.now())) {
                throw new InvalidTokenException("expired");
            }
            List<String> roles = claims.getStringListClaim("roles");
            List<String> scopes = claims.getStringListClaim("scopes");
            return new VerifiedToken(claims.getSubject(),
                    roles == null ? Set.of() : Set.copyOf(roles),
                    scopes == null ? null : Set.copyOf(scopes),
                    exp.toInstant());
        } catch (ParseException | JOSEException e) {
            throw new InvalidTokenException("malformed token");
        }
    }

    private RSAPublicKey publicKey(String kid) {
        if (kid == null) return null;
        RSAPublicKey cached = publicKeys.get(kid);
        if (cached != null) return cached;
        for (SigningKeyEntity k : keys.allPublicKeys()) {      // not cached yet: load every key once
            publicKeys.put(k.getKid(), parsePublicKey(k.getPublicKey()));
        }
        return publicKeys.get(kid);
    }

    private static RSAPublicKey parsePublicKey(String pem) {
        try {
            String body = pem.replace("-----BEGIN PUBLIC KEY-----", "")
                    .replace("-----END PUBLIC KEY-----", "")
                    .replaceAll("\\s", "");
            byte[] der = Base64.getDecoder().decode(body);
            return (RSAPublicKey) KeyFactory.getInstance("RSA").generatePublic(new X509EncodedKeySpec(der));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("could not read public key", e);
        }
    }
}
