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

    /** A registration that has not proved its email yet: it cannot sign in and nobody is told of it. */
    public static MemberEntity pending(String displayName, String email) {
        MemberEntity member = new MemberEntity("human", displayName, email, null);
        member.active = false;
        return member;
    }

    public boolean isPending() {
        return "human".equals(kind) && !active && passwordHash == null
                && channeliId == null && emailVerifiedAt == null;
    }

    /** Only for a pending registration, which no other service has seen yet. */
    public void rename(String name) { displayName = name; updatedAt = Instant.now(); }

    /** The email is proved: the registration becomes a member, still at version 1. */
    public void verify(String hash) {
        passwordHash = hash;
        emailVerifiedAt = Instant.now();
        active = true;
        updatedAt = emailVerifiedAt;
    }

    public void addEmailLogin(String address, String hash) {
        email = address;
        passwordHash = hash;
        emailVerifiedAt = Instant.now();
        touch();
    }

    public void releaseEmail() { email = null; updatedAt = Instant.now(); }

    /** A first Channel i sign-in. The institute's address, when given, counts as verified. */
    public static MemberEntity fromChanneli(String displayName, String channeliId, String email) {
        MemberEntity member = new MemberEntity("human", displayName, email, null);
        member.channeliId = channeliId;
        member.emailVerifiedAt = email == null ? null : member.createdAt;
        return member;
    }

    public void linkChanneli(String id) { channeliId = id; touch(); }
    public void updateName(String name) { displayName = name; touch(); }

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
