package identity.outbox;

import com.google.protobuf.InvalidProtocolBufferException;
import com.google.protobuf.Timestamp;
import com.google.protobuf.util.JsonFormat;
import contracts.events.EventEnvelope;
import org.springframework.stereotype.Service;
import org.springframework.transaction.annotation.Propagation;
import org.springframework.transaction.annotation.Transactional;

import java.time.Instant;
import java.util.List;
import java.util.UUID;
import java.util.function.Consumer;

@Service
public class OutboxService {

    private final OutboxRepository outbox;

    public OutboxService(OutboxRepository outbox) {
        this.outbox = outbox;
    }

    /**
     * Writes one event row. MANDATORY means this fails unless the caller already has a
     * transaction, so an event can never be saved on its own, apart from its change.
     *
     * @param type    routing key, e.g. "member.created"
     * @param payload sets the oneof, e.g. b -> b.setMemberCreated(...)
     */
    @Transactional(propagation = Propagation.MANDATORY)
    public void add(String type, Consumer<EventEnvelope.Builder> payload) {
        UUID id = UUID.randomUUID();
        Instant now = Instant.now();

        EventEnvelope.Builder envelope = EventEnvelope.newBuilder()
                .setEventId(id.toString())
                .setType(type)
                .setOccurredAt(Timestamp.newBuilder()
                        .setSeconds(now.getEpochSecond())
                        .setNanos(now.getNano()))
                .setProducer("identity");
        payload.accept(envelope);

        try {
            String json = JsonFormat.printer()
                    .preservingProtoFieldNames()
                    .omittingInsignificantWhitespace()
                    .print(envelope);
            outbox.save(new OutboxEvent(id, type, json, null));
        } catch (InvalidProtocolBufferException e) {
            throw new IllegalStateException("could not serialize event " + type, e);
        }
    }

    /** The next batch to publish, oldest first. */
    @Transactional(readOnly = true)
    public List<OutboxEvent> pending() {
        return outbox.findTop100ByPublishedAtIsNullOrderByCreatedAtAsc();
    }

    /** Called only after the broker has confirmed the event. */
    @Transactional
    public void markPublished(UUID id) {
        outbox.findById(id).ifPresent(OutboxEvent::markPublished);
    }
}