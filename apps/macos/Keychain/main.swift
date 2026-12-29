import Foundation

final class Listener: NSObject, NSXPCListenerDelegate {
    private let store = LocalAccountStore()
    func listener(_ listener: NSXPCListener, shouldAcceptNewConnection connection: NSXPCConnection) -> Bool {
        guard let requirement = AccountIdentity.requirement(AccountIdentity.app) else { return false }
        connection.setCodeSigningRequirement(requirement)
        connection.exportedInterface = NSXPCInterface(with: AccountStore.self)
        connection.exportedObject = store
        connection.resume()
        return true
    }
}

let delegate = Listener()
let listener = NSXPCListener.service()
listener.delegate = delegate
listener.resume()
