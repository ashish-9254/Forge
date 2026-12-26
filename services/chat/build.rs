// Generates the Rust types from contracts/ at build time. protox reads the .proto files
// itself, so no protoc install is needed.
fn main() -> Result<(), Box<dyn std::error::Error>> {
    let root = "../../contracts/proto";
    println!("cargo:rerun-if-changed={root}");
    println!("cargo:rerun-if-changed=migrations");
    let files = protox::compile(["events/events.proto"], [root])?;
    prost_build::Config::new().compile_fds(files)?;
    Ok(())
}
