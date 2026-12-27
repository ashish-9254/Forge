//! Types generated from contracts/proto. The module names must match the proto packages.

#![allow(dead_code, clippy::all)]

pub mod identity {
    include!(concat!(env!("OUT_DIR"), "/identity.rs"));
    include!(concat!(env!("OUT_DIR"), "/identity.serde.rs"));
}

pub mod common {
    include!(concat!(env!("OUT_DIR"), "/common.rs"));
}

pub mod tracker {
    include!(concat!(env!("OUT_DIR"), "/tracker.rs"));
}

pub mod events {
    include!(concat!(env!("OUT_DIR"), "/events.rs"));
}

pub mod chat {
    include!(concat!(env!("OUT_DIR"), "/chat.rs"));
    include!(concat!(env!("OUT_DIR"), "/chat.serde.rs"));
}
