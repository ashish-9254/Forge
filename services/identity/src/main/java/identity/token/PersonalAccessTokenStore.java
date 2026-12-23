package identity.token;

import org.springframework.jdbc.core.JdbcTemplate;
import org.springframework.jdbc.core.RowMapper;
import org.springframework.stereotype.Repository;

import java.sql.Array;
import java.sql.PreparedStatement;
import java.sql.SQLException;
import java.sql.Timestamp;
import java.time.Instant;
import java.util.List;
import java.util.Optional;
import java.util.Set;
import java.util.TreeSet;
import java.util.UUID;

/** The personal_access_tokens table. Only the hash of a token is ever stored. */
@Repository
public class PersonalAccessTokenStore {

    public record Pat(UUID id, UUID memberId, String name, Set<String> scopes,
                      Instant expiresAt, Instant revokedAt, Instant lastUsedAt, Instant createdAt) {}

    private static final String COLUMNS =
            "id, member_id, name, scopes, expires_at, revoked_at, last_used_at, created_at";

    private static final RowMapper<Pat> MAPPER = (rs, row) -> {
        Array scopes = rs.getArray("scopes");
        return new Pat(
                rs.getObject("id", UUID.class),
                rs.getObject("member_id", UUID.class),
                rs.getString("name"),
                Set.copyOf(List.of((String[]) scopes.getArray())),
                rs.getTimestamp("expires_at").toInstant(),
                instant(rs.getTimestamp("revoked_at")),
                instant(rs.getTimestamp("last_used_at")),
                rs.getTimestamp("created_at").toInstant());
    };

    private final JdbcTemplate jdbc;

    public PersonalAccessTokenStore(JdbcTemplate jdbc) {
        this.jdbc = jdbc;
    }

    public void insert(UUID id, UUID memberId, String name, String tokenHash, Set<String> scopes, Instant expiresAt) {
        jdbc.update(con -> {
            PreparedStatement ps = con.prepareStatement(
                    "insert into personal_access_tokens (id, member_id, name, token_hash, scopes, expires_at, created_at) "
                            + "values (?, ?, ?, ?, ?, ?, ?)");
            ps.setObject(1, id);
            ps.setObject(2, memberId);
            ps.setString(3, name);
            ps.setString(4, tokenHash);
            ps.setArray(5, con.createArrayOf("text", new TreeSet<>(scopes).toArray(String[]::new)));
            ps.setTimestamp(6, Timestamp.from(expiresAt));
            ps.setTimestamp(7, Timestamp.from(Instant.now()));
            return ps;
        });
    }

    public Optional<Pat> findByHash(String tokenHash) {
        return jdbc.query("select " + COLUMNS + " from personal_access_tokens where token_hash = ?", MAPPER, tokenHash)
                .stream().findFirst();
    }

    public Optional<Pat> findById(UUID id) {
        return jdbc.query("select " + COLUMNS + " from personal_access_tokens where id = ?", MAPPER, id)
                .stream().findFirst();
    }

    /** A member's own tokens, newest first, revoked and expired ones included. */
    public List<Pat> findByMember(UUID memberId) {
        return jdbc.query("select " + COLUMNS + " from personal_access_tokens where member_id = ? order by created_at desc, id",
                MAPPER, memberId);
    }

    /**
     * Revokes a token if it belongs to the member. Revoking twice keeps the first time. Returns false
     * when there is no such token for that member, so someone else's token looks like a missing one.
     */
    public boolean revoke(UUID id, UUID memberId, Instant now) {
        return jdbc.update("update personal_access_tokens set revoked_at = coalesce(revoked_at, ?) where id = ? and member_id = ?",
                Timestamp.from(now), id, memberId) == 1;
    }

    public void touch(UUID id, Instant now) {
        jdbc.update("update personal_access_tokens set last_used_at = ? where id = ?", Timestamp.from(now), id);
    }

    private static Instant instant(Timestamp t) {
        return t == null ? null : t.toInstant();
    }
}
