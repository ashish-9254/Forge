package identity.outbox;

import contracts.events.EventEnvelope;
import org.junit.jupiter.api.Test;
import org.springframework.amqp.core.Message;

import java.util.UUID;

import static org.junit.jupiter.api.Assertions.assertEquals;

class OutboxPublisherTest {

    @Test
    void messageCarriesProtobufBytesAndReadableProperties() throws Exception {
        UUID id = UUID.fromString("6daca9c0-1d11-443f-90c4-46e768bad098");
        // The shape Postgres hands back: reordered keys, 64-bit numbers as strings.
        String json = """
                {"type": "member.created", "event_id": "6daca9c0-1d11-443f-90c4-46e768bad098",
                 "producer": "identity", "occurred_at": "2026-12-10T09:46:43.882553357Z",
                 "member_created": {"member": {"id": "05aa9b56-c654-4fd0-9aef-2249598a9815",
                   "kind": "MEMBER_KIND_HUMAN", "active": true, "version": "1",
                   "display_name": "Forge Admin"}}}
                """;

        Message message = OutboxPublisher.toMessage(new OutboxEvent(id, "member.created", json, null));

        EventEnvelope envelope = EventEnvelope.parseFrom(message.getBody());
        assertEquals("member.created", envelope.getType());
        assertEquals(id.toString(), envelope.getEventId());
        assertEquals("Forge Admin", envelope.getMemberCreated().getMember().getDisplayName());
        assertEquals(1, envelope.getMemberCreated().getMember().getVersion());

        assertEquals(id.toString(), message.getMessageProperties().getMessageId());
        assertEquals("member.created", message.getMessageProperties().getType());
        assertEquals("application/x-protobuf", message.getMessageProperties().getContentType());
    }
}