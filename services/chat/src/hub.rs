//! The open WebSocket connections of this instance, and what lives only in memory with them:
//! who is online and who is typing. It only delivers: callers decide who may see a frame.

use std::collections::{HashMap, HashSet};
use std::sync::{Mutex, MutexGuard};
use std::time::{SystemTime, UNIX_EPOCH};

use pbjson_types::Timestamp;
use tokio::sync::mpsc;
use uuid::Uuid;

use crate::contracts::chat::server_frame::Frame;
use crate::contracts::chat::{Presence, PresenceChanged, PresenceStatus, ServerFrame};

/// Frames waiting for one connection. A browser that falls this far behind is cut off and
/// reads what it missed after reconnecting.
const QUEUE: usize = 256;

#[derive(Default)]
struct State {
    next: u64,
    connections: HashMap<u64, (Uuid, mpsc::Sender<ServerFrame>)>,
    /// Stays set for a short while after the last connection closes, so a reload is silent.
    online: HashSet<Uuid>,
    /// (member, channel) to the number of the latest "typing" frame.
    typing: HashMap<(Uuid, Uuid), u64>,
}

impl State {
    fn connected(&self, member: Uuid) -> bool {
        self.connections.values().any(|(owner, _)| *owner == member)
    }

    fn send(&mut self, member: Uuid, frame: Frame) {
        let frame = ServerFrame { frame: Some(frame) };
        // Dropping a full queue's sender ends that connection.
        self.connections.retain(|_, (owner, sender)| {
            *owner != member || sender.try_send(frame.clone()).is_ok()
        });
    }
}

#[derive(Default)]
pub struct Hub {
    state: Mutex<State>,
}

impl Hub {
    /// Registers a connection. The flag is true if the member was offline until now.
    pub fn add(&self, member: Uuid) -> (u64, mpsc::Receiver<ServerFrame>, bool) {
        let mut state = self.lock();
        state.next += 1;
        let id = state.next;
        let (sender, receiver) = mpsc::channel(QUEUE);
        state.connections.insert(id, (member, sender));
        let came_online = state.online.insert(member);
        (id, receiver, came_online)
    }

    /// Forgets a connection. True if the member now has none.
    pub fn remove(&self, member: Uuid, id: u64) -> bool {
        let mut state = self.lock();
        state.connections.remove(&id);
        !state.connected(member)
    }

    /// Sends to every connection of one member.
    pub fn send(&self, member: Uuid, frame: Frame) {
        self.lock().send(member, frame);
    }

    /// Tells the viewers that a member is online, if that is still true.
    pub fn announce_online(&self, member: Uuid, viewers: &[Uuid]) {
        let mut state = self.lock();
        if !state.online.contains(&member) {
            return;
        }
        for viewer in viewers {
            state.send(*viewer, presence(member, PresenceStatus::Online));
        }
    }

    /// Marks a member offline and tells the viewers, unless they have reconnected.
    pub fn announce_offline(&self, member: Uuid, viewers: &[Uuid]) {
        let mut state = self.lock();
        if state.connected(member) || !state.online.remove(&member) {
            return;
        }
        for viewer in viewers {
            state.send(*viewer, presence(member, PresenceStatus::Offline));
        }
    }

    /// Records a "typing" frame and returns its number.
    pub fn start_typing(&self, member: Uuid, channel: Uuid) -> u64 {
        let mut state = self.lock();
        state.next += 1;
        let number = state.next;
        state.typing.insert((member, channel), number);
        number
    }

    /// Ends typing. With a number, only if no newer frame has arrived. True if it ended.
    pub fn stop_typing(&self, member: Uuid, channel: Uuid, number: Option<u64>) -> bool {
        let mut state = self.lock();
        let current = state.typing.get(&(member, channel)).copied();
        let ends = current.is_some() && (number.is_none() || number == current);
        if ends {
            state.typing.remove(&(member, channel));
        }
        ends
    }

    /// The channels a member is typing in.
    pub fn typing_in(&self, member: Uuid) -> Vec<Uuid> {
        let state = self.lock();
        let keys = state.typing.keys();
        keys.filter(|k| k.0 == member).map(|k| k.1).collect()
    }

    fn lock(&self) -> MutexGuard<'_, State> {
        self.state.lock().expect("hub lock")
    }
}

/// An offline frame carries the moment the member was last seen.
fn presence(member: Uuid, status: PresenceStatus) -> Frame {
    let last_seen = (status == PresenceStatus::Offline).then(|| {
        let now = SystemTime::now()
            .duration_since(UNIX_EPOCH)
            .unwrap_or_default();
        Timestamp {
            seconds: now.as_secs() as i64,
            nanos: now.subsec_nanos() as i32,
        }
    });
    Frame::Presence(PresenceChanged {
        presence: Some(Presence {
            member_id: member.to_string(),
            status: status as i32,
            last_seen,
        }),
    })
}

#[cfg(test)]
mod tests {
    use super::*;
    use crate::contracts::chat::Pong;

    #[test]
    fn frames_reach_only_that_member_and_a_stuck_connection_is_dropped() {
        let hub = Hub::default();
        let (aman, riya) = (Uuid::new_v4(), Uuid::new_v4());
        let (_, mut first, _) = hub.add(aman);
        let (_, mut other, _) = hub.add(riya);

        hub.send(aman, Frame::Pong(Pong {}));
        assert!(first.try_recv().is_ok());
        assert!(other.try_recv().is_err());

        for _ in 0..=QUEUE {
            hub.send(aman, Frame::Pong(Pong {}));
        }
        assert_eq!(hub.lock().connections.len(), 1);
    }

    #[test]
    fn a_member_goes_offline_only_after_the_last_connection() {
        let hub = Hub::default();
        let (aman, riya) = (Uuid::new_v4(), Uuid::new_v4());
        let (_, mut riya_frames, _) = hub.add(riya);
        let (first, _a, came_online) = hub.add(aman);
        let (second, _b, again) = hub.add(aman);
        assert!(came_online && !again);

        assert!(!hub.remove(aman, first));
        assert!(hub.remove(aman, second));
        // A reload before the grace period ends: still online, nothing to announce.
        let (third, _c, came_online) = hub.add(aman);
        assert!(!came_online);
        hub.announce_offline(aman, &[riya]);
        assert!(riya_frames.try_recv().is_err());

        hub.remove(aman, third);
        hub.announce_offline(aman, &[riya]);
        hub.announce_offline(aman, &[riya]);
        assert!(riya_frames.try_recv().is_ok());
        assert!(riya_frames.try_recv().is_err());
    }

    #[test]
    fn a_newer_typing_frame_outlives_an_older_timer() {
        let hub = Hub::default();
        let (aman, room) = (Uuid::new_v4(), Uuid::new_v4());
        let old = hub.start_typing(aman, room);
        let new = hub.start_typing(aman, room);
        assert!(!hub.stop_typing(aman, room, Some(old)));
        assert_eq!(hub.typing_in(aman), vec![room]);
        assert!(hub.stop_typing(aman, room, Some(new)));
        assert!(!hub.stop_typing(aman, room, None));
    }
}
