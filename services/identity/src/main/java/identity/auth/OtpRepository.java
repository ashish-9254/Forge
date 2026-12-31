package identity.auth;

import org.springframework.data.jpa.repository.JpaRepository;
import org.springframework.data.jpa.repository.Modifying;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.query.Param;

import java.time.Instant;
import java.util.Optional;
import java.util.UUID;

public interface OtpRepository extends JpaRepository<OtpEntity, UUID> {

    /** Only the newest unused code for an address counts. */
    Optional<OtpEntity> findFirstByEmailAndUsedAtIsNullOrderByCreatedAtDesc(String email);

    /** Takes one of the code's tries. 0 means it is used, expired or out of tries. */
    @Modifying(flushAutomatically = true)
    @Query("update OtpEntity o set o.attempts = o.attempts + 1 "
            + "where o.id = :id and o.usedAt is null and o.expiresAt > :now and o.attempts < :max")
    int countAttempt(@Param("id") UUID id, @Param("now") Instant now, @Param("max") int max);

    @Modifying(flushAutomatically = true)
    @Query("update OtpEntity o set o.usedAt = :now where o.id = :id and o.usedAt is null")
    int claim(@Param("id") UUID id, @Param("now") Instant now);
}
