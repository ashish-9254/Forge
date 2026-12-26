//! The open WebSocket connections of this instance. It only delivers: whoever calls `send`
//! has already decided that the member may see the frame.

use std::collections::HashMap;
use std::sync::atomic::{AtomicU64, Ordering};
use std::sync::{Mutex, MutexGuard};

use tokio::sync::mpsc;
use uuid::Uuid;

use crate::contracts::chat::ServerFrame;
use crate::contracts::chat::server_frame::Frame;

/// Frames waiting for one connection. A browser that falls this far behind is cut off and
/// reads what it missed after reconnecting.
const QUEUE: usize = 256;

#[derive(Default)]
pub struct Hub {
    next: AtomicU64,
    connections: Mutex<HashMap<u64, (Uuid, mpsc::Sender<ServerFrame>)>>,
}

impl Hub {
    pub fn add(&self, member: Uuid) -> (u64, mpsc::Receiver<ServerFrame>) {
        let id = self.next.fetch_add(1, Ordering::Relaxed);
        let (sender, receiver) = mpsc::channel(QUEUE);
        self.lock().insert(id, (member, sender));
        (id, receiver)
    }

    pub fn remove(&self, id: u64) {
        self.lock().remove(&id);
    }

    /// Sends to every connection of one member.
    pub fn send(&self, member: Uuid, frame: Frame) {
        let frame = ServerFrame { frame: Some(frame) };
        // Dropping a full queue's sender ends that connection.
        self.lock().retain(|_, (owner, sender)| {
            *owner != member || sender.try_send(frame.clone()).is_ok()
        });
    }

    fn lock(&self) -> MutexGuard<'_, HashMap<u64, (Uuid, mpsc::Sender<ServerFrame>)>> {
        self.connections.lock().expect("hub lock")
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::contracts::chat::Pong;

    #[test]
    fn frames_reach_only_that_member_and_a_stuck_connection_is_dropped() {
        let hub = Hub::default();
        let (aman, riya) = (Uuid::new_v4(), Uuid::new_v4());
        let (_, mut first) = hub.add(aman);
        let (_, mut other) = hub.add(riya);

        hub.send(aman, Frame::Pong(Pong {}));
        assert!(first.try_recv().is_ok());
        assert!(other.try_recv().is_err());

        for _ in 0..=QUEUE {
            hub.send(aman, Frame::Pong(Pong {}));
        }
        assert_eq!(hub.lock().len(), 1);
    }
}
