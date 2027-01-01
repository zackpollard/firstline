import Foundation

#if canImport(Security)
    import Security
#endif

/// Where secrets are kept: the keychain, or a dictionary in tests.
public protocol Vault: Sendable {
    /// Throws when it can't be read just now, as after a restart until the phone is unlocked. That isn't "empty".
    func all() throws -> [String: Data]
    func set(_ name: String, to data: Data) throws
    func remove(_ name: String) throws
}

#if canImport(Security)
    /// The keychain, in the group that the app shares with its extension. Items stay on this phone and in no backup.
    /// They can be read once the phone was unlocked after a restart: with a stricter setting, a page at night could only
    /// be shown without its text.
    public struct Keychain: Vault {
        public struct Failed: Error { public let status: OSStatus }

        let service: String
        let group: String

        public init(service: String, group: String) {
            (self.service, self.group) = (service, group)
        }

        private var items: [CFString: Any] {
            [
                kSecClass: kSecClassGenericPassword, kSecAttrService: service, kSecAttrAccessGroup: group,
                kSecUseDataProtectionKeychain: true,
            ]
        }

        public func all() throws -> [String: Data] {
            // Apple doesn't give out the secrets of several items at once, so first their names.
            guard
                let list = try copy([kSecMatchLimit: kSecMatchLimitAll, kSecReturnAttributes: true]) as? [[String: Any]]
            else { return [:] }
            var all: [String: Data] = [:]
            for name in list.compactMap({ $0[kSecAttrAccount as String] as? String }) {
                all[name] = try copy([kSecAttrAccount: name, kSecReturnData: true]) as? Data
            }
            return all
        }

        /// Nil when there's nothing like it.
        private func copy(_ what: [CFString: Any]) throws -> CFTypeRef? {
            var found: CFTypeRef?
            let status = SecItemCopyMatching(items.merging(what) { $1 } as CFDictionary, &found)
            guard status == errSecSuccess || status == errSecItemNotFound else { throw Failed(status: status) }
            return found
        }

        public func set(_ name: String, to data: Data) throws {
            var item = items
            item[kSecAttrAccount] = name
            var status = SecItemUpdate(item as CFDictionary, [kSecValueData: data] as CFDictionary)
            if status == errSecItemNotFound {
                item[kSecValueData] = data
                item[kSecAttrAccessible] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
                status = SecItemAdd(item as CFDictionary, nil)
            }
            guard status == errSecSuccess else { throw Failed(status: status) }
        }

        public func remove(_ name: String) throws {
            var item = items
            item[kSecAttrAccount] = name
            let status = SecItemDelete(item as CFDictionary)
            guard status == errSecSuccess || status == errSecItemNotFound else { throw Failed(status: status) }
        }
    }
#endif
