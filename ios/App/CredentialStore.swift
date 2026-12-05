import Foundation
import MusicGoKit
import Security

/// 进入链接里有令牌，所以存钥匙串，且不随备份换到别的设备。
enum CredentialStore {
    private static var item: [CFString: Any] {
        [
            kSecClass: kSecClassGenericPassword,
            kSecAttrService: "musicgo.entry-link",
            kSecAttrAccount: "default",
        ]
    }

    static func load() -> EntryLink? {
        var query = item
        query[kSecReturnData] = true
        var result: CFTypeRef?
        guard SecItemCopyMatching(query as CFDictionary, &result) == errSecSuccess, let data = result as? Data else {
            return nil
        }
        return try? JSONDecoder().decode(EntryLink.self, from: data)
    }

    static func save(_ link: EntryLink) {
        clear()
        guard let data = try? JSONEncoder().encode(link) else { return }
        var attributes = item
        attributes[kSecValueData] = data
        attributes[kSecAttrAccessible] = kSecAttrAccessibleAfterFirstUnlockThisDeviceOnly
        SecItemAdd(attributes as CFDictionary, nil)
    }

    static func clear() {
        SecItemDelete(item as CFDictionary)
    }
}
