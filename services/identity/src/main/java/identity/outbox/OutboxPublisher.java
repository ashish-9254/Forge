package identity.outbox;

import com.google.protobuf.InvalidProtocolBufferException;
import com.google.protobuf.util.JsonFormat;
import contracts.events.EventEnvelope;
import org.slf4j.Logger;
import org.slf4j.LoggerFactory;
import org.springframework.amqp.core.Message;
import org.springframework.amqp.core.MessageDeliveryMode;
import org.springframework.amqp.core.MessageProperties;
import org.springframework.amqp.rabbit.core.RabbitTemplate;
import org.springframework.scheduling.annotation.Scheduled;
import org.springframework.stereotype.Component;
import org.springframework.boot.autoconfigure.condition.ConditionalOnProperty;

import java.util.List;

@ConditionalOnProperty(name = "outbox.publisher.enabled", havingValue = "true", matchIfMissing = true)

/** Sends unpublished outbox rows to RabbitMQ, oldest first, and marks each one after the broker confirms it. */
@Component
public class OutboxPublisher {

    public static final String EXCHANGE = "forge.events";

    private static final Logger log = LoggerFactory.getLogger(OutboxPublisher.class);

    private final OutboxService outbox;
    private final RabbitTemplate rabbit;

    public OutboxPublisher(OutboxService outbox, RabbitTemplate rabbit) {
        this.outbox = outbox;
        this.rabbit = rabbit;
    }

    @Scheduled(fixedDelay = 1000)
    public void publishPending() {
        List<OutboxEvent> pending = outbox.pending();
        if (pending.isEmpty()) return;
        try {
            rabbit.invoke(ops -> {
                for (OutboxEvent event : pending) {
                    ops.send(EXCHANGE, event.getType(), toMessage(event));
                    ops.waitForConfirmsOrDie(5000);        // the broker has it
                    outbox.markPublished(event.getId());   // only now is it safe to mark
                    log.info("published {} event_id={}", event.getType(), event.getId());
                }
                return null;
            });
        } catch (Exception e) {
            // RabbitMQ down or slow: stop here to keep order, and retry on the next tick.
            log.warn("outbox publish failed, will retry: {}", e.getMessage());
        }
    }

    /** Stored JSON back to the contract type, sent as binary protobuf with readable properties. */
    static Message toMessage(OutboxEvent event) {
        EventEnvelope.Builder envelope = EventEnvelope.newBuilder();
        try {
            JsonFormat.parser().merge(event.getPayload(), envelope);
        } catch (InvalidProtocolBufferException e) {
            throw new IllegalStateException("outbox row " + event.getId() + " is not a valid event", e);
        }
        MessageProperties props = new MessageProperties();
        props.setContentType("application/x-protobuf");
        props.setMessageId(event.getId().toString());
        props.setType(event.getType());
        props.setDeliveryMode(MessageDeliveryMode.PERSISTENT);
        if (event.getCorrelationId() != null) {
            props.setCorrelationId(event.getCorrelationId());
        }
        return new Message(envelope.build().toByteArray(), props);
    }
}