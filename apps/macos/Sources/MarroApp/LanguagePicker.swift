import SwiftUI
import MarroCoreKit

extension Notification.Name {
    static let marroLanguageChanged = Notification.Name("MarroLanguageChanged")
}

struct LanguagePicker: View {
    @State private var pending: AppLanguage?
    private let current = AppLanguage.current()

    var body: some View {
        Picker(L("语言 / Language"), selection: Binding(
            get: { pending ?? current },
            set: { pending = $0 == current ? nil : $0 }
        )) {
            Text(L("跟随系统")).tag(AppLanguage.system)
            Text(verbatim: "简体中文").tag(AppLanguage.simplifiedChinese)
            Text(verbatim: "English").tag(AppLanguage.english)
        }
        .pickerStyle(.menu)
        .alert(L("重新打开 Marro？"), isPresented: Binding(
            get: { pending != nil },
            set: { if !$0 { pending = nil } }
        ), presenting: pending) { language in
            Button(L("切换并重新打开")) {
                language.save()
                NotificationCenter.default.post(name: .marroLanguageChanged, object: nil)
            }
            Button(L("取消"), role: .cancel) {}
        } message: { _ in
            Text(L("语言设置只影响 Marro。重新打开会中断正在进行的任务，请先保存工作。"))
        }
    }
}
