import Foundation

#if canImport(CryptoKit)
    import CryptoKit
#else
    import Crypto
#endif

/// What only this phone has, one set for each server. Firstline seals every message for the public key by RFC 8291, so
/// neither Apple nor the relay can read it.
public struct PhoneKeys: Codable, Equatable, Sendable {
    let secret: Data
    let auth: Data

    public init() {
        secret = P256.KeyAgreement.PrivateKey().rawRepresentation
        auth = SymmetricKey(size: .bits128).withUnsafeBytes { Data($0) }
    }

    init(secret: Data, auth: Data) {
        (self.secret, self.auth) = (secret, auth)
    }

    /// 65 bytes: the uncompressed point. Empty when the keys were damaged.
    var publicKey: Data {
        (try? P256.KeyAgreement.PrivateKey(rawRepresentation: secret).publicKey.x963Representation) ?? Data()
    }

    /// The most that a push service takes.
    static let largest = 4096

    /// Nil when it's for somebody else, or damaged. The form is one record of RFC 8188.
    func open(_ sealed: Data) -> Data? {
        let sealed = Data(sealed)  // counts from zero
        guard sealed.count <= Self.largest, sealed.count > 21, sealed[20] == 65, sealed.count > 86 + 16 else {
            return nil
        }
        let salt = sealed[0..<16]
        let size = sealed[16..<20].reduce(0) { $0 << 8 | Int($1) }
        let sender = sealed[21..<86]
        let record = sealed[86...]
        guard record.count <= size else { return nil }
        do {
            let mine = try P256.KeyAgreement.PrivateKey(rawRepresentation: secret)
            let shared = try mine.sharedSecretFromKeyAgreement(with: .init(x963Representation: sender))
            let input = shared.hkdfDerivedSymmetricKey(
                using: SHA256.self, salt: auth,
                sharedInfo: Data("WebPush: info\0".utf8) + mine.publicKey.x963Representation + sender,
                outputByteCount: 32)
            let derive = { (what: String, bytes: Int) in
                HKDF<SHA256>.deriveKey(
                    inputKeyMaterial: input, salt: salt, info: Data("Content-Encoding: \(what)\0".utf8),
                    outputByteCount: bytes)
            }
            let nonce = try derive("nonce", 12).withUnsafeBytes { try AES.GCM.Nonce(data: $0) }
            let box = try AES.GCM.SealedBox(nonce: nonce, ciphertext: record.dropLast(16), tag: record.suffix(16))
            let padded = try AES.GCM.open(box, using: derive("aes128gcm", 16))
            // Zeros fill it up, and a two in front of them says that this record is the last one.
            guard let end = padded.lastIndex(where: { $0 != 0 }), padded[end] == 2 else { return nil }
            return Data(padded[..<end])
        } catch {
            return nil
        }
    }
}

/// SHA-256 in lowercase hexadecimal.
func hash(_ text: String) -> String { Data(SHA256.hash(data: Data(text.utf8))).hexadecimal }
