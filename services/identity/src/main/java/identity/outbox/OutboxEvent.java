package identity.outbox;

import jakarta.persistence.Column;
import jakarta.persistence.Entity;
import jakarta.persistence.Id;
import jakarta.persistence.Table;
import org.hibernate.annotations.ColumnTransformer;

import java.time.Instant;
import java.util.UUID;

/** One event waiting to be sent to RabbitMQ. Written in the same transaction as the change it describes. */
@Entity
@Table(name = "outbox_events")
public class OutboxEvent {

    @Id
    private UUID id;                 // also the event_id that consumers dedupe on

    private String type;             // routing key, e.g. "member.created"

    // JSON kept as text in Java and cast to jsonb on write, so no JSON library is needed here.
    @Column(columnDefinition = "jsonb")
    @ColumnTransformer(write = "?::jsonb")
    private String payload;

    private String correlationId;
    private Instant createdAt;
    private Instant publishedAt;     // null until the broker has it

    protected OutboxEvent() {}       // required by JPA

    public OutboxEvent(UUID id, String type, String payload, String correlationId) {
        this.id = id;
        this.type = type;
        this.payload = payload;
        this.correlationId = correlationId;
        this.createdAt = Instant.now();
    }

    public void markPublished() { this.publishedAt = Instant.now(); }

    public UUID getId() { return id; }
    public String getType() { return type; }
    public String getPayload() { return payload; }
    public String getCorrelationId() { return correlationId; }
    public Instant getCreatedAt() { return createdAt; }
    public Instant getPublishedAt() { return publishedAt; }
}