package identity.token;

import jakarta.annotation.PostConstruct;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.beans.factory.annotation.Value;
import org.springframework.stereotype.Service;

import javax.crypto.Cipher;
import javax.crypto.spec.GCMParameterSpec;
import javax.crypto.spec.SecretKeySpec;
import java.nio.charset.StandardCharsets;
import java.security.GeneralSecurityException;
import java.security.KeyFactory;
import java.security.KeyPair;
import java.security.KeyPairGenerator;
import java.security.MessageDigest;
import java.security.PrivateKey;
import java.security.SecureRandom;
import java.security.spec.PKCS8EncodedKeySpec;
import java.util.Base64;
import java.util.List;
import java.util.UUID;

@Service
public class SigningKeyService {

    private static final Logger log = LoggerFactory.getLogger(SigningKeyService.class);

    private final SigningKeyRepository keys;
    private final SecretKeySpec aesKey;
    private final SecureRandom random = new SecureRandom();

    private String activeKid;
    private PrivateKey activePrivateKey;

    public SigningKeyService(SigningKeyRepository keys, @Value("${signing.key-secret}") String secret) {
        this.keys = keys;
        this.aesKey = new SecretKeySpec(sha256(secret), "AES");
    }

    /** Runs once at startup, before the gRPC server accepts calls. */
    @PostConstruct
    void init() {
        SigningKeyEntity active = keys.findFirstByRetiredAtIsNullOrderByCreatedAtDesc()
                .orElseGet(this::generate);
        this.activePrivateKey = decryptPrivateKey(active.getPrivateKeyEnc());
        this.activeKid = active.getKid();
        log.info("Signing key ready: kid={}", activeKid);
    }

    public String activeKid() { return activeKid; }

    public PrivateKey activePrivateKey() { return activePrivateKey; }

    /** Every public key, including retired ones, so tokens signed before a rotation still verify. */
    public List<SigningKeyEntity> allPublicKeys() { return keys.findAll(); }

    private SigningKeyEntity generate() {
        try {
            KeyPairGenerator generator = KeyPairGenerator.getInstance("RSA");
            generator.initialize(2048);
            KeyPair pair = generator.generateKeyPair();
            String kid = UUID.randomUUID().toString().substring(0, 8);
            SigningKeyEntity saved = keys.save(new SigningKeyEntity(
                    kid, toPem(pair.getPublic().getEncoded()), encrypt(pair.getPrivate().getEncoded())));
            log.info("Generated new signing key: kid={}", kid);
            return saved;
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException("could not generate signing key", e);
        }
    }

    private String encrypt(byte[] plain) throws GeneralSecurityException {
        byte[] iv = new byte[12];
        random.nextBytes(iv);
        Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
        cipher.init(Cipher.ENCRYPT_MODE, aesKey, new GCMParameterSpec(128, iv));
        byte[] encrypted = cipher.doFinal(plain);
        byte[] out = new byte[iv.length + encrypted.length];
        System.arraycopy(iv, 0, out, 0, iv.length);
        System.arraycopy(encrypted, 0, out, iv.length, encrypted.length);
        return Base64.getEncoder().encodeToString(out);
    }

    private PrivateKey decryptPrivateKey(String stored) {
        try {
            byte[] in = Base64.getDecoder().decode(stored);
            Cipher cipher = Cipher.getInstance("AES/GCM/NoPadding");
            cipher.init(Cipher.DECRYPT_MODE, aesKey, new GCMParameterSpec(128, in, 0, 12));
            byte[] pkcs8 = cipher.doFinal(in, 12, in.length - 12);
            return KeyFactory.getInstance("RSA").generatePrivate(new PKCS8EncodedKeySpec(pkcs8));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(
                    "could not decrypt the signing key; is SIGNING_KEY_SECRET the one it was created with?", e);
        }
    }

    private static String toPem(byte[] der) {
        String body = Base64.getMimeEncoder(64, "\n".getBytes(StandardCharsets.UTF_8)).encodeToString(der);
        return "-----BEGIN PUBLIC KEY-----\n" + body + "\n-----END PUBLIC KEY-----\n";
    }

    private static byte[] sha256(String text) {
        try {
            return MessageDigest.getInstance("SHA-256").digest(text.getBytes(StandardCharsets.UTF_8));
        } catch (GeneralSecurityException e) {
            throw new IllegalStateException(e);
        }
    }
}