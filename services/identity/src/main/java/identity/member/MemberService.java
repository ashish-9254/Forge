package identity.member;

import contracts.events.MemberCreated;
import contracts.identity.MemberKind;
import contracts.identity.MemberSummary;
import identity.outbox.OutboxService;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Transactional;

import java.util.Set;

@Service
public class MemberService {

    private final MemberRepository members;
    private final OutboxService outbox;

    public MemberService(MemberRepository members, OutboxService outbox) {
        this.members = members;
        this.outbox = outbox;
    }

    /** Saves the member and its member.created event in one transaction. */
    @Transactional
    public MemberEntity create(String kind, String displayName, String email,
                               String passwordHash, Set<String> roles) {
        MemberEntity member = new MemberEntity(kind, displayName, email, passwordHash);
        roles.forEach(member::grantRole);
        members.save(member);

        MemberSummary summary = toSummary(member);
        outbox.add("member.created", e -> e.setMemberCreated(
                MemberCreated.newBuilder().setMember(summary)));
        return member;
    }

    /** The small shape other services cache. Never includes email or roles. */
    public static MemberSummary toSummary(MemberEntity m) {
        return MemberSummary.newBuilder()
                .setId(m.getId().toString())
                .setDisplayName(m.getDisplayName())
                .setAvatarUrl(m.getAvatarUrl() == null ? "" : m.getAvatarUrl())
                .setActive(m.isActive())
                .setKind("bot".equals(m.getKind()) ? MemberKind.MEMBER_KIND_BOT : MemberKind.MEMBER_KIND_HUMAN)
                .setVersion(m.getVersion())
                .build();
    }
}