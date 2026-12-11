package identity.token;

import jakarta.persistence.Entity;
import jakarta.persistence.Id;
import jakarta.persistence.Table;

import java.time.Instant;

@Entity
@Table(name = "signing_keys")
public class SigningKeyEntity {

    @Id
    private String kid;             // key id, written into every token header

    private String publicKey;       // PEM, safe to share
    private String privateKeyEnc;   // base64(iv + AES-GCM ciphertext), never the raw key
    private Instant createdAt;
    private Instant retiredAt;      // set when rotated out; the public key stays so old tokens verify

    protected SigningKeyEntity() {}

    public SigningKeyEntity(String kid, String publicKey, String privateKeyEnc) {
        this.kid = kid;
        this.publicKey = publicKey;
        this.privateKeyEnc = privateKeyEnc;
        this.createdAt = Instant.now();
    }

    public String getKid() { return kid; }
    public String getPublicKey() { return publicKey; }
    public String getPrivateKeyEnc() { return privateKeyEnc; }
    public Instant getCreatedAt() { return createdAt; }
    public Instant getRetiredAt() { return retiredAt; }
}