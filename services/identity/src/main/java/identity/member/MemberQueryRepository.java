package identity.member;

import org.springframework.data.domain.Pageable;
import org.springframework.data.jpa.repository.Query;
import org.springframework.data.repository.Repository;
import org.springframework.data.repository.query.Param;

import java.util.List;
import java.util.UUID;

/** The member queries for administration and search; MemberRepository stays plain. */
public interface MemberQueryRepository extends Repository<MemberEntity, UUID> {

    @Query("select count(m) from MemberEntity m join m.roles r where r = 'admin' and m.active = true")
    long countActiveAdmins();

    /** Active human members whose name matches the LIKE pattern (already lower-cased and escaped with a backslash). */
    @Query("""
            select m from MemberEntity m
            where m.active = true and m.kind = 'human' and lower(m.displayName) like :pattern escape '\\'
            order by m.displayName
            """)
    List<MemberEntity> search(@Param("pattern") String pattern, Pageable page);

    @Query("""
            select m from MemberEntity m
            where m.active = true and m.kind = 'human' and lower(m.displayName) like :pattern escape '\\'
              and :role member of m.roles
            order by m.displayName
            """)
    List<MemberEntity> searchByRole(@Param("pattern") String pattern, @Param("role") String role, Pageable page);
}
