package identity.auth;

import contracts.events.MemberCreated;
import contracts.events.MemberUpdated;
import contracts.identity.MemberSummary;
import identity.member.MemberEntity;
import identity.member.MemberRepository;
import identity.member.MemberService;
import identity.outbox.OutboxService;
import io.grpc.Status;
import org.springframework.stereotype.Service;
import org.springframework.transaction.PlatformTransactionManager;
import org.springframework.transaction.support.TransactionTemplate;

/** Signs in a Channel i user, creating or linking their member the first time. */
@Service
public class ChanneliLoginService {

    private final OmniportClient omniport;
    private final MemberRepository members;
    private final OutboxService outbox;
    private final SessionService sessions;
    private final TransactionTemplate tx;

    public ChanneliLoginService(OmniportClient omniport, MemberRepository members, OutboxService outbox,
                                SessionService sessions, PlatformTransactionManager transactions) {
        this.omniport = omniport;
        this.members = members;
        this.outbox = outbox;
        this.sessions = sessions;
        this.tx = new TransactionTemplate(transactions);
    }

    public SessionService.Session login(String code, String redirectUri) {
        // Channel i is called before the transaction, so no connection is held while waiting.
        OmniportClient.Profile profile = omniport.fetch(code, redirectUri);
        return tx.execute(status -> sessions.open(memberFor(profile)));
    }

    private MemberEntity memberFor(OmniportClient.Profile profile) {
        MemberEntity known = members.findByChanneliId(profile.userId()).orElse(null);
        if (known != null) {
            requireActive(known);
            if (!known.getDisplayName().equals(profile.name())) {
                known.updateName(profile.name());
                updated(known);
            }
            return known;
        }

        MemberEntity holder = profile.email() == null ? null
                : members.findByEmail(profile.email()).orElse(null);
        // Only a verified address makes two logins one member.
        if (holder != null && holder.getEmailVerifiedAt() != null && holder.getChanneliId() == null) {
            requireActive(holder);
            holder.linkChanneli(profile.userId());
            updated(holder);
            return holder;
        }
        String email = profile.email();
        if (holder != null && holder.isPending()) {
            holder.releaseEmail();
            members.saveAndFlush(holder);
        } else if (holder != null) {
            email = null;   // someone else's unverified account has it
        }
        MemberEntity member = members.save(
                MemberEntity.fromChanneli(profile.name(), profile.userId(), email));
        MemberSummary summary = MemberService.toSummary(member);
        outbox.add("member.created", e -> e.setMemberCreated(MemberCreated.newBuilder().setMember(summary)));
        return member;
    }

    private static void requireActive(MemberEntity member) {
        if (!member.isActive()) {
            throw Status.PERMISSION_DENIED.withDescription("this account is deactivated").asRuntimeException();
        }
    }

    private void updated(MemberEntity member) {
        MemberSummary summary = MemberService.toSummary(member);
        outbox.add("member.updated", e -> e.setMemberUpdated(MemberUpdated.newBuilder().setMember(summary)));
    }
}
