package identity.auth;

import jakarta.persistence.Entity;
import jakarta.persistence.Id;
import jakarta.persistence.Table;

import java.time.Instant;
import java.util.UUID;

/** One emailed code. Only hashes are stored, of the code and of the password asked with it. */
@Entity
@Table(name = "otp_codes")
public class OtpEntity {

    @Id
    private UUID id;

    private UUID memberId;
    private String email;
    private String purpose;         // "register" or "add_email"
    private String codeHash;
    private String passwordHash;
    private Instant expiresAt;
    private int attempts;
    private Instant usedAt;
    private Instant createdAt;

    protected OtpEntity() {}        // required by JPA

    public OtpEntity(UUID memberId, String email, String purpose, String codeHash,
                     String passwordHash, Instant expiresAt) {
        this.id = UUID.randomUUID();
        this.memberId = memberId;
        this.email = email;
        this.purpose = purpose;
        this.codeHash = codeHash;
        this.passwordHash = passwordHash;
        this.expiresAt = expiresAt;
        this.createdAt = Instant.now();
    }

    public UUID getId() { return id; }
    public UUID getMemberId() { return memberId; }
    public String getPurpose() { return purpose; }
    public String getCodeHash() { return codeHash; }
    public String getPasswordHash() { return passwordHash; }
}
