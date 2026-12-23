package identity.member;

import jakarta.persistence.CollectionTable;
import jakarta.persistence.Column;
import jakarta.persistence.ElementCollection;
import jakarta.persistence.Entity;
import jakarta.persistence.FetchType;
import jakarta.persistence.Id;
import jakarta.persistence.JoinColumn;
import jakarta.persistence.Table;

import java.time.Instant;
import java.util.HashSet;
import java.util.Set;
import java.util.UUID;

@Entity
@Table(name = "members")
public class MemberEntity {

    @Id
    private UUID id;

    private String kind;            // "human" or "bot"
    private String displayName;
    private String avatarUrl;
    private String email;
    private Instant emailVerifiedAt;
    private String channeliId;
    private String passwordHash;
    private boolean active = true;
    private long version = 1;       // bumped by touch() on every change; carried by events
    private Instant createdAt;
    private Instant updatedAt;

    // Platform roles ("admin", "mentor", "developer"), one row each in member_roles.
    @ElementCollection(fetch = FetchType.EAGER)
    @CollectionTable(name = "member_roles", joinColumns = @JoinColumn(name = "member_id"))
    @Column(name = "role")
    private Set<String> roles = new HashSet<>();

    protected MemberEntity() {}     // required by JPA

    public MemberEntity(String kind, String displayName, String email, String passwordHash) {
        this.id = UUID.randomUUID();
        this.kind = kind;
        this.displayName = displayName;
        this.email = email;
        this.passwordHash = passwordHash;
        this.createdAt = Instant.now();
        this.updatedAt = this.createdAt;
    }

    /** Call on every change after creation: bumps the version and the update time. */
    public void touch() {
        this.version++;
        this.updatedAt = Instant.now();
    }

    public void grantRole(String role) { roles.add(role); }
    public void deactivate() { active = false; touch(); }
    public void replaceRoles(Set<String> next) { roles.clear(); roles.addAll(next); touch(); }

    public UUID getId() { return id; }
    public String getKind() { return kind; }
    public String getDisplayName() { return displayName; }
    public String getAvatarUrl() { return avatarUrl; }
    public String getEmail() { return email; }
    public Instant getEmailVerifiedAt() { return emailVerifiedAt; }
    public String getChanneliId() { return channeliId; }
    public String getPasswordHash() { return passwordHash; }
    public boolean isActive() { return active; }
    public long getVersion() { return version; }
    public Set<String> getRoles() { return roles; }
}