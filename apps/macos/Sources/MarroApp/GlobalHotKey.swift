import AppKit
import Carbon

/// Registers a global macOS shortcut (default: ⇧⌘M) using Carbon RegisterEventHotKey.
@MainActor
final class GlobalHotKey {
    private(set) var isRegistered = false
    private var hotKeyRef: EventHotKeyRef?
    private var handlerRef: EventHandlerRef?
    private let callback: @MainActor () -> Void

    init(keyCode: UInt32 = UInt32(kVK_ANSI_M), modifiers: UInt32 = UInt32(cmdKey | shiftKey), onTrigger: @escaping @MainActor () -> Void) {
        self.callback = onTrigger
        register(keyCode: keyCode, modifiers: modifiers)
    }

    deinit {
        if let hk = hotKeyRef { UnregisterEventHotKey(hk) }
        if let hr = handlerRef { RemoveEventHandler(hr) }
    }

    private func register(keyCode: UInt32, modifiers: UInt32) {
        var eventType = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
        let selfPtr = Unmanaged.passUnretained(self).toOpaque()
        let status = InstallEventHandler(
            GetApplicationEventTarget(),
            { _, _, userData in
                guard let userData else { return noErr }
                let instance = Unmanaged<GlobalHotKey>.fromOpaque(userData).takeUnretainedValue()
                Task { @MainActor in
                    instance.callback()
                }
                return noErr
            },
            1,
            &eventType,
            selfPtr,
            &handlerRef
        )
        guard status == noErr else { return }

        let hotKeyID = EventHotKeyID(signature: OSType(0x4D52524F), id: 1) // 'MRRO'
        isRegistered = RegisterEventHotKey(keyCode, modifiers, hotKeyID, GetApplicationEventTarget(), 0, &hotKeyRef) == noErr
        if !isRegistered, let handlerRef {
            RemoveEventHandler(handlerRef)
            self.handlerRef = nil
        }
    }
}
