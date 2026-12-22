import CryptoKit
import Foundation
import Security

struct CarKey: Codable {
    let vin: String
    let secret: Data

    init(vin: String) {
        self.vin = vin
        secret = P256.KeyAgreement.PrivateKey().rawRepresentation
    }

    var fingerprint: String {
        guard let key = try? P256.KeyAgreement.PrivateKey(rawRepresentation: secret) else { return "无效钥匙" }
        return SHA256.hash(data: key.publicKey.x963Representation).prefix(5).map { String(format: "%02X", $0) }.joined()
    }

    // Tesla VehicleLocalName uses a truncated VIN digest for BLE discovery only.
    var beacon: String {
        "S" + Insecure.SHA1.hash(data: Data(vin.utf8)).prefix(8).map { String(format: "%02x", $0) }.joined() + "C"
    }

    private static func query(_ scope: String) -> [String: Any] {
        [kSecClass as String: kSecClassGenericPassword,
         kSecAttrService as String: "com.teslamatepush.mile.ble.driver.v1",
         kSecAttrAccount as String: Data(SHA256.hash(data: Data(scope.utf8))).base64EncodedString()]
    }

    enum Failure: Error { case keychain }

    static func load(_ scope: String) throws -> CarKey? {
        var q = query(scope)
        q[kSecReturnData as String] = true
        var item: CFTypeRef?
        let status = SecItemCopyMatching(q as CFDictionary, &item)
        if status == errSecItemNotFound { return nil }
        guard status == errSecSuccess, let data = item as? Data else { throw Failure.keychain }
        return try JSONDecoder().decode(Self.self, from: data)
    }

    func save(_ scope: String) throws {
        var q = Self.query(scope)
        q[kSecAttrAccessible as String] = kSecAttrAccessibleWhenPasscodeSetThisDeviceOnly
        q[kSecValueData as String] = try JSONEncoder().encode(self)
        guard SecItemAdd(q as CFDictionary, nil) == errSecSuccess else { throw Failure.keychain }
    }

    static func remove(_ scope: String) throws {
        guard SecItemDelete(query(scope) as CFDictionary) == errSecSuccess else { throw Failure.keychain }
    }
}
