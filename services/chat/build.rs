// Generates the Rust types and gRPC code from contracts/ at build time. protox reads the
// .proto files itself, so no protoc install is needed. pbjson adds the standard protobuf
// JSON mapping, which is what travels over the WebSocket.
use protox::prost::Message;

fn main() -> Result<(), Box<dyn std::error::Error>> {
    let root = "../../contracts/proto";
    println!("cargo:rerun-if-changed={root}");
    println!("cargo:rerun-if-changed=migrations");
    let protos = [
        "events/events.proto",
        "identity/identity.proto",
        "chat/chat.proto",
        "tracker/tracker.proto",
    ];
    let fds = protox::compile(protos, [root])?;
    let descriptors = fds.encode_to_vec();
    tonic_prost_build::configure()
        .extern_path(".google.protobuf.Timestamp", "::pbjson_types::Timestamp")
        .extern_path(".google.protobuf.Struct", "::pbjson_types::Struct")
        .compile_fds(fds)?;
    pbjson_build::Builder::new()
        .register_descriptors(&descriptors)?
        .extern_path(".google.protobuf.Timestamp", "::pbjson_types::Timestamp")
        .build(&[".identity", ".chat"])?;
    Ok(())
}
