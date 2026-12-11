package identity.token;

import org.springframework.data.jpa.repository.JpaRepository;

import java.util.Optional;

public interface SigningKeyRepository extends JpaRepository<SigningKeyEntity, String> {

    /** The key used to sign new tokens. */
    Optional<SigningKeyEntity> findFirstByRetiredAtIsNullOrderByCreatedAtDesc();
}