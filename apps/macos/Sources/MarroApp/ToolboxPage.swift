import SwiftUI
import MarroCoreKit

struct ToolboxPage: View {
    let client: UnixSocketClient
    var promptRequest = 0
    @State private var tools: ToolboxList

    init(client: UnixSocketClient, tools: ToolboxList = ToolboxList(), promptRequest: Int = 0) {
        self.client = client
        self.promptRequest = promptRequest
        _tools = State(initialValue: tools)
    }

    var body: some View {
        HSplitView {
            VStack(alignment: .leading, spacing: 0) {
                Text(L("工具箱")).font(.title2.bold()).padding(.horizontal, 14)
                    .frame(height: 54)
                List(tools.items, selection: $tools.selected) { item in
                    Label(item.title, systemImage: item.icon)
                        .lineLimit(1).padding(.vertical, 4).help(item.title).tag(item)
                }
                .listStyle(.inset)
                .scrollContentBackground(.hidden)
                Divider()
                HStack(spacing: 12) {
                    Menu {
                        ForEach(tools.available) { item in
                            Button(item.title, systemImage: item.icon) { tools.add(item) }
                        }
                    } label: {
                        Label(L("添加工具"), systemImage: "plus")
                    }
                    .menuStyle(.borderlessButton).menuIndicator(.hidden).fixedSize()
                    .disabled(tools.available.isEmpty).help(L("添加预置工具"))
                    Button(L("移除工具"), systemImage: "minus") { tools.removeSelection() }
                        .disabled(tools.selected == nil).help(L("移除选中的入口，可通过加号恢复"))
                }
                .buttonStyle(.borderless).labelStyle(.iconOnly)
                .padding(.horizontal, 14).frame(height: 38)
            }
            .frame(minWidth: 166, idealWidth: 176, maxWidth: 188, maxHeight: .infinity)
            .background(.background.secondary)
            Group {
                if let selected = tools.selected {
                    ToolboxDetail(item: selected, client: client).id(selected)
                } else {
                    ContentUnavailableView(L("选择一个工具"), systemImage: "wrench.and.screwdriver",
                                           description: Text(L("从左侧选择工具，或点左下角的「＋」添加入口。")))
                }
            }
            .frame(minWidth: 350, maxWidth: .infinity, maxHeight: .infinity)
        }
        .onChange(of: promptRequest, initial: true) {
            if promptRequest > 0 { tools.add(.prompts) }
        }
        .onChange(of: tools.items) { tools.save() }
    }
}

private struct ToolboxDetail: View {
    let item: ToolboxItem
    let client: UnixSocketClient
    var body: some View {
        if let url = item.url {
            VStack(spacing: 0) {
                HStack {
                    Text(item.title).font(.title2.bold()).lineLimit(1)
                    Spacer()
                    Link(destination: url) {
                        Label(url.host?.replacingOccurrences(of: "www.", with: "") ?? item.title,
                              systemImage: "arrow.up.right.square").lineLimit(1)
                    }.help(L("在浏览器中打开 %@", url.absoluteString))
                }
                .padding(.horizontal, 16).frame(height: 54)
                Divider()
                switch item {
                case .models: ToolboxModels()
                case .skills: ToolboxSkills()
                default:
                    if let guide = ToolboxGuide(item) {
                        GuidePage(guide: guide, url: url, client: client)
                    }
                }
            }
        } else {
            PromptLibrary()
        }
    }
}
