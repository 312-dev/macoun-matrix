// Standalone Albert deviceActivation probe.
//
// Builds the same MacOSConfig identity the bridge sends (from the relay
// hardware key) and calls rustpush::activation::activate directly. No Apple ID
// login, no anisette, no NAC validation data are involved: activate() only
// generates a CSR, FairPlay-signs the ActivationInfo and POSTs to Albert.
//
// Set MACOUN_ALBERT_BODY_FILE so the patched activation.rs dumps Albert's full
// response body to that path. HWKEY points at relay/state/hwkey.b64.
//
// Build/run (needs protoc on PATH, and the macOS host feature set):
//   PROTOC=$(which protoc) \
//   HWKEY=.../relay/state/hwkey.b64 MACOUN_ALBERT_BODY_FILE=/.../body.xml \
//   cargo run --release --example albert_probe \
//     --no-default-features --features hardware-key,anisette-remote-v3
//
// It makes exactly one request to albert.apple.com. No credentials are read or
// written; only the non-secret device identity is printed.

use std::sync::RwLock;

use keystore::software::{NoEncryptor, SoftwareKeystore, SoftwareKeystoreState};
use rustpush::macos::{HardwareConfig, MacOSConfig};
use rustpush::activation::activate;
use serde_json::Value;

#[tokio::main]
async fn main() {
    let hwkey_path = std::env::var("HWKEY").expect("set HWKEY to hwkey.b64 path");
    let raw = std::fs::read_to_string(&hwkey_path).expect("read hwkey");
    let mut clean: String = raw.chars().filter(|c| !c.is_whitespace() && *c != '=').collect();
    while clean.len() % 4 != 0 { clean.push('='); }
    let json_bytes = base64::decode(&clean).expect("base64 decode hwkey");
    let d: Value = serde_json::from_slice(&json_bytes).expect("parse hwkey json");

    let inner: HardwareConfig =
        serde_json::from_value(d["inner"].clone()).expect("parse inner HardwareConfig");
    let version = d["version"].as_str().unwrap_or("13.6.4").to_string();
    let protocol_version = d["protocol_version"].as_u64().unwrap_or(1660) as u32;
    let device_id = d["device_id"].as_str()
        .map(|s| s.to_string())
        .unwrap_or_else(|| inner.platform_uuid.clone());
    let icloud_ua = d["icloud_ua"].as_str()
        .unwrap_or("com.apple.iCloudHelper/282 CFNetwork/1568.100.1 Darwin/22.5.0")
        .to_string();
    let aoskit_version = d["aoskit_version"].as_str()
        .unwrap_or("com.apple.AOSKit/282 (com.apple.accountsd/113)")
        .to_string();

    // Report the exact (non-secret) identity being activated.
    eprintln!("product_type   = {}", inner.product_name);
    eprintln!("product_version= {}", version);
    eprintln!("build_version  = {}", inner.os_build_num);
    eprintln!("device_class   = MacOS");
    eprintln!("?device=       = MacOS");

    let config = MacOSConfig {
        inner,
        version,
        protocol_version,
        device_id,
        icloud_ua,
        aoskit_version,
        udid: None,
    };

    keystore::init_keystore(SoftwareKeystore {
        state: RwLock::new(SoftwareKeystoreState::default()),
        update_state: Box::new(|_s| {}),
        encryptor: NoEncryptor,
    });

    match activate(&config).await {
        Ok(_kp) => eprintln!("RESULT: activate() OK (Albert returned a DeviceCertificate)"),
        Err(e) => eprintln!("RESULT: activate() Err: {:?}", e),
    }
    if let Ok(p) = std::env::var("MACOUN_ALBERT_BODY_FILE") {
        eprintln!("Full Albert body written to {}", p);
    }
}
