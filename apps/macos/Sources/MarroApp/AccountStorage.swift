import Foundation
import Security
import CryptoKit

@objc(MarroAccountStore)
protocol AccountStore {
    // nil reads, empty data removes, nonempty data writes.
    func access(_ account: String, value: Data?, interactive: Bool, reply: @escaping (OSStatus, Data?) -> Void)
}

enum AccountIdentity {
    static let app = "com.aidoki.marro"
    static let service = app + ".keys"

    // Authenticate both peers by their own signing leaf, never by bundle ID alone.
    static func requirement(_ identifier: String) -> String? {
        var code: SecCode?
        var executable: SecStaticCode?
        var info: CFDictionary?
        guard SecCodeCopySelf([], &code) == errSecSuccess, let code,
              SecCodeCopyStaticCode(code, [], &executable) == errSecSuccess, let executable,
              SecCodeCopySigningInformation(executable, SecCSFlags(rawValue: kSecCSSigningInformation), &info) == errSecSuccess,
              let certs = (info as? [String: Any])?[kSecCodeInfoCertificates as String] as? [SecCertificate],
              let leaf = certs.first else { return nil }
        let fingerprint = Insecure.SHA1.hash(data: SecCertificateCopyData(leaf) as Data)
            .map { String(format: "%02x", $0) }.joined()
        return "identifier \"\(identifier)\" and certificate leaf = H\"\(fingerprint)\""
    }
}

final class LocalAccountStore: NSObject, AccountStore {
    private let queue = DispatchQueue(label: "Marro.AccountStore")
    func access(_ account: String, value: Data?, interactive: Bool, reply: @escaping (OSStatus, Data?) -> Void) {
        guard ["go", "zen", "deepseek"].contains(account) else { reply(errSecParam, nil); return }
        queue.sync {
            // The login keychain is file based. Its UI policy is process-wide.
            var previous = DarwinBoolean(false)
            guard SecKeychainGetUserInteractionAllowed(&previous) == errSecSuccess,
                  SecKeychainSetUserInteractionAllowed(interactive) == errSecSuccess else {
                reply(errSecInteractionNotAllowed, nil)
                return
            }
            defer { SecKeychainSetUserInteractionAllowed(previous.boolValue) }
            var query: [String: Any] = [
                kSecClass as String: kSecClassGenericPassword,
                kSecAttrService as String: AccountIdentity.app + ".account",
                kSecAttrAccount as String: account
            ]
            guard let value else {
                query[kSecReturnData as String] = true
                var data: CFTypeRef?
                let status = SecItemCopyMatching(query as CFDictionary, &data)
                reply(status, data as? Data)
                return
            }
            guard interactive else { reply(errSecInteractionNotAllowed, nil); return }
            if value.isEmpty {
                reply(SecItemDelete(query as CFDictionary), nil)
                return
            }
            let update = [kSecValueData as String: value]
            var status = SecItemUpdate(query as CFDictionary, update as CFDictionary)
            if status == errSecItemNotFound {
                query[kSecValueData as String] = value
                status = SecItemAdd(query as CFDictionary, nil)
            }
            reply(status, nil)
        }
    }
}

#if !MARRO_KEY_SERVICE
enum AccountStorage {
    private static let local = LocalAccountStore()

    // Called off the main thread. An unavailable signed service must not cause
    // a read under a different identity or a silent switch to another account.
    static func access(_ account: String, value: Data? = nil, interactive: Bool = false) throws -> Data {
        var status = errSecNotAvailable
        var data: Data?
        let reply: (OSStatus, Data?) -> Void = { status = $0; data = $1 }
        if Bundle.main.object(forInfoDictionaryKey: "MarroKeyService") as? Bool == true {
            guard let requirement = AccountIdentity.requirement(AccountIdentity.service) else {
                throw NSError(domain: NSOSStatusErrorDomain, code: Int(errSecNotAvailable))
            }
            let connection = NSXPCConnection(serviceName: AccountIdentity.service)
            connection.setCodeSigningRequirement(requirement)
            connection.remoteObjectInterface = NSXPCInterface(with: AccountStore.self)
            connection.resume()
            defer { connection.invalidate() }
            let proxy = connection.synchronousRemoteObjectProxyWithErrorHandler { _ in }
            (proxy as? AccountStore)?.access(account, value: value, interactive: interactive, reply: reply)
        } else {
            local.access(account, value: value, interactive: interactive, reply: reply)
        }
        if status == errSecItemNotFound { return Data() }
        guard status == errSecSuccess, value != nil || data != nil else {
            throw NSError(domain: NSOSStatusErrorDomain, code: Int(status))
        }
        return data ?? Data()
    }
}
#endif
