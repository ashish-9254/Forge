// Generates the Rust types and gRPC code from contracts/ at build time. protox reads the
// .proto files itself, so no protoc install is needed.
fn main() -> Result<(), Box<dyn std::error::Error>> {
    let root = "../../contracts/proto";
    println!("cargo:rerun-if-changed={root}");
    println!("cargo:rerun-if-changed=migrations");
    let protos = [
        "events/events.proto",
        "identity/identity.proto",
        "chat/chat.proto",
    ];
    tonic_prost_build::configure().compile_fds(protox::compile(protos, [root])?)?;
    Ok(())
}
