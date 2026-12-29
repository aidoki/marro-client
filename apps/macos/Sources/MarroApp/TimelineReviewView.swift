import SwiftUI
import MarroCoreKit

extension Notification.Name {
    static let reviewUpdated = Notification.Name("MarroReviewUpdated")
}

private func clock(_ ms: Int64) -> String {
    String(MarroFormat.shortTime(fromUnixMs: ms).suffix(5))
}

@MainActor @Observable final class ReviewDay {
    let snapshot = PageSnapshot<TimelineReview>()
    var limit = 12
    var expanded = Set<String>()
    var foldedOpen = false
    var position: String?
    var generating = false
}

@MainActor @Observable final class TimelineBrowser {
    let visibility: SessionVisibility
    let tasks = PageSnapshot<[TaskItem]>()
    let days = RecentPages<Date, ReviewDay> { ReviewDay() }
    var review = true
    var day = Calendar.current.startOfDay(for: Date())
    var refresh = 0
    var taskPosition: String?

    init(visibility: SessionVisibility = .read()) { self.visibility = visibility }

    func reviewUpdated() {
        days.forEach { if !$0.generating { $0.snapshot.invalidate() } }
        refresh += 1
    }
}

struct TimelineReviewView: View {
    let client: UnixSocketClient
    @Bindable var browser: TimelineBrowser
    let onSelectSession: (String) -> Void
    private var day: Date { Calendar.current.startOfDay(for: browser.day) }
    private var page: ReviewDay { browser.days.page(for: day) }
    private var review: TimelineReview? { page.snapshot.value }
    private var generating: Bool { page.generating }

    var body: some View {
        VStack(alignment: .leading, spacing: 0) {
            HStack(spacing: 8) {
                Button { move(-1) } label: { Image(systemName: "chevron.left") }.help(L("前一天"))
                DatePicker(L("日期"), selection: $browser.day, in: ...Date(), displayedComponents: .date)
                    .labelsHidden().fixedSize()
                Button { move(1) } label: { Image(systemName: "chevron.right") }
                    .disabled(Calendar.current.isDateInToday(day)).help(L("后一天"))
                Button(L("今天")) { browser.day = Calendar.current.startOfDay(for: Date()) }
                Spacer()
                if generating {
                    ProgressView().controlSize(.small)
                    Text(L("正在归纳…")).foregroundStyle(.secondary)
                } else if let r = review, !r.cli.isEmpty, r.pending > 0 {
                    Button { Task { await load(generate: true) } } label: {
                        Label(r.failed ? L("重试归纳") : L("归纳阶段"), systemImage: "sparkles")
                    }.help(L("用 %@ 归纳已结束的阶段，可能消耗模型额度。每次最多处理 48 条新活动。", r.cli))
                }
            }
            .padding(.horizontal, 20).padding(.vertical, 12)
            .disabled(generating)
            if let message = page.snapshot.failure {
                Text(message).font(.callout).foregroundStyle(.orange).padding(.horizontal, 20)
            }
            if let review {
                ReviewContent(review: review, page: page, onSelectSession: onSelectSession).id(day)
            } else if page.snapshot.failure == nil {
                ProgressView().frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                Spacer()
            }
        }
        .task(id: day) { await load() }
        .onChange(of: browser.refresh) { if !generating { Task { await load(force: true) } } }
    }

    private func move(_ amount: Int) {
        browser.day = Calendar.current.date(byAdding: .day, value: amount, to: day) ?? day
    }

    private func load(generate: Bool = false, force: Bool = false) async {
        let target = page, date = day, visibility = browser.visibility
        guard !target.generating else { return }
        if generate {
            target.generating = true
            target.snapshot.invalidate()
        }
        await target.snapshot.load(force: force || generate) { [client] in
            try await client.timelineReview(day: date, generate: generate, visibility: visibility)
        }
        if generate { target.generating = false }
    }
}

struct ReviewContent: View {
    let review: TimelineReview
    @Bindable var page: ReviewDay
    let onSelectSession: (String) -> Void
    private var phases: [TimelineReview.Phase] { review.phases ?? [] }
    private var folded: [TimelineReview.Step] { review.folded ?? [] }

    private static func isUnassignedProject(_ project: String) -> Bool {
        project.isEmpty || project == "未归属项目" || project == "No project"
    }

    private static func isGenericTitle(_ title: String) -> Bool {
        let trimmed = title.trimmingCharacters(in: .whitespacesAndNewlines)
        if trimmed.isEmpty || trimmed.hasPrefix("<") { return true }
        let vague = ["继续处理项目任务", "Continue project work", "处理会话交接", "处理旁支会话任务", "例行活动", "Routine activity", "处理文件变更", "Update files"]
        return vague.contains(trimmed)
    }

    private static func highlightScore(_ phase: TimelineReview.Phase) -> Int {
        let project = phase.steps.first?.project ?? ""
        let commits = phase.steps.reduce(0) { $0 + $1.commits }
        let files = Set(phase.steps.flatMap { $0.files ?? [] }.filter { $0 != "文件编辑" && $0 != "File edit" }).count
        var score = 0
        if !isUnassignedProject(project) { score += 30 }
        if phase.ai { score += 25 }
        score += min(40, commits * 20)
        score += min(32, files * 8)
        if phase.status == "verified" { score += 15 }
        else if phase.status == "blocked" { score += 8 }
        if !phase.summary.isEmpty { score += 10 }
        score += min(20, max(0, Int((phase.end - phase.start) / 60_000)))
        score += min(15, max(0, Int(phase.tokens / 200_000)))
        if isGenericTitle(phase.title) { score -= 50 }
        return score
    }

    private var highlights: [TimelineReview.Phase] {
        let ranked = phases.sorted { lhs, rhs in
            let lScore = Self.highlightScore(lhs)
            let rScore = Self.highlightScore(rhs)
            if lScore != rScore { return lScore > rScore }
            return lhs.end > rhs.end
        }
        var picked: [TimelineReview.Phase] = []
        var seenTitles = Set<String>()
        var seenProjects = Set<String>()
        for phase in ranked where picked.count < 3 {
            let key = phase.title.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            let project = phase.steps.first?.project ?? ""
            guard !key.isEmpty, !seenTitles.contains(key), !seenProjects.contains(project) else { continue }
            seenTitles.insert(key)
            if !Self.isUnassignedProject(project) { seenProjects.insert(project) }
            picked.append(phase)
        }
        for phase in ranked where picked.count < 3 {
            let key = phase.title.trimmingCharacters(in: .whitespacesAndNewlines).lowercased()
            guard !key.isEmpty, !seenTitles.contains(key) else { continue }
            seenTitles.insert(key)
            picked.append(phase)
        }
        return picked
    }

    @ViewBuilder
    private func highlightRow(_ phase: TimelineReview.Phase) -> some View {
        let project = phase.steps.first?.project ?? ""
        let badge: (String, Color)? = phase.status == "verified"
            ? (L("已验证"), .green)
            : phase.status == "blocked" ? (L("待跟进"), .orange) : nil
        VStack(alignment: .leading, spacing: 2) {
            HStack(alignment: .firstTextBaseline, spacing: 6) {
                if !project.isEmpty {
                    Text(project)
                        .font(.callout.weight(.medium))
                        .foregroundStyle(.secondary)
                    Text("·").foregroundStyle(.tertiary)
                }
                Text(phase.title)
                    .font(.callout.weight(.medium))
                    .lineLimit(1)
                if let badge {
                    Spacer(minLength: 4)
                    Text(badge.0)
                        .font(.caption.weight(.medium))
                        .foregroundStyle(badge.1)
                        .fixedSize()
                }
            }
            if !phase.summary.isEmpty {
                Text(phase.summary)
                    .font(.caption)
                    .foregroundStyle(.secondary)
                    .lineLimit(2)
                    .lineSpacing(2)
            }
        }
        .textSelection(.enabled)
    }

    private var source: String {
        if review.cli.isEmpty { return L("本地归纳 · 可在简报设置中选择 AI 工具并开启自动归纳") }
        if review.failed { return L("部分时段未能归纳，已保留本地结果。") }
        if review.automatic == false {
            return L("自动归纳已关闭 · 阶段停止更新 15 分钟后可手动归纳")
        }
        if review.waiting > 0 { return L("阶段停止更新 15 分钟后由 %@ 自动归纳", MarroFormat.agentDisplayName(review.cli)) }
        if review.pending > 0 { return L("本地结果 · 可用 %@ 归纳", MarroFormat.agentDisplayName(review.cli)) }
        return L("已归纳")
    }

    private func failureRow(_ issue: TimelineReview.Issue) -> some View {
        let period = "\(clock(issue.start))–\(clock(issue.end))"
        let project = issue.project.isEmpty ? period : "\(issue.project) · \(period)"
        let tool = issue.cli.isEmpty ? "" : MarroFormat.agentDisplayName(issue.cli) + " · "
        return VStack(alignment: .leading, spacing: 3) {
            Label(project, systemImage: "exclamationmark.triangle").foregroundStyle(.orange)
            Text(tool + issue.reason)
            if issue.at > 0 {
                let when = MarroFormat.shortTime(fromUnixMs: issue.at)
                let detail = L("%@ 失败 · 已尝试 %@ 次", when, issue.attempts)
                let retry = review.automatic != false && issue.retryAt > 0 ? L("最快 %@ 自动重试", MarroFormat.shortTime(fromUnixMs: issue.retryAt)) : L("可手动重试")
                Text(detail + " · " + retry).foregroundStyle(.secondary)
            }
        }.font(.caption).textSelection(.enabled)
    }

    var body: some View {
        ScrollView {
            LazyVStack(alignment: .leading, spacing: 0) {
                if !phases.isEmpty {
                    VStack(alignment: .leading, spacing: 7) {
                        HStack {
                            Label(L("当日重点"), systemImage: "scope").font(.headline)
                            Spacer()
                            Text(L("%@ 个阶段", phases.count)).font(.callout).foregroundStyle(.secondary)
                        }
                        VStack(alignment: .leading, spacing: 8) {
                            ForEach(highlights) { phase in
                                highlightRow(phase)
                            }
                        }
                        Text(source).font(.caption).foregroundStyle(.secondary)
                        if let issues = review.issues, !issues.isEmpty {
                            failureRow(issues[0])
                            if issues.count > 1 {
                                DisclosureGroup(L("另有 %@ 个时段归纳失败", issues.count - 1)) {
                                    ForEach(issues.indices.dropFirst(), id: \.self) { index in
                                        failureRow(issues[index]).frame(maxWidth: .infinity, alignment: .leading)
                                    }
                                }.font(.caption)
                            }
                        }
                        if review.cli.isEmpty || review.issues?.contains(where: { ["llm.auth", "unavailable", "llm.not_configured"].contains($0.code) }) == true {
                            Button(L("设置简报工具…")) {
                                NotificationCenter.default.post(name: Notification.Name("MarroShowSetup"), object: nil)
                            }.buttonStyle(.link).font(.callout)
                        }
                    }
                    .padding(14).background(.quaternary.opacity(0.6), in: RoundedRectangle(cornerRadius: 12))
                    .padding(.bottom, 16)
                    ForEach(phases.prefix(page.limit)) { phase in
                        PhaseRow(phase: phase, onSelectSession: onSelectSession, expanded: Binding(
                            get: { page.expanded.contains(phase.id) },
                            set: { if $0 { page.expanded.insert(phase.id) } else { page.expanded.remove(phase.id) } }
                        ))
                    }
                    if phases.count > page.limit {
                        Button(L("显示更多阶段（还有 %@ 个）", phases.count - page.limit)) { page.limit += 12 }
                            .frame(maxWidth: .infinity).padding(.bottom, 16)
                    }
                } else {
                    ContentUnavailableView(folded.isEmpty ? L("这一天没有可见活动") : L("这一天只有例行活动"),
                                           systemImage: "calendar").padding(.vertical, 45)
                }
                if !folded.isEmpty {
                    Divider().padding(.bottom, 12)
                    DisclosureGroup(isExpanded: $page.foldedOpen) {
                        ForEach(folded) { step in
                            StepRow(step: step, onSelectSession: onSelectSession)
                        }
                    } label: {
                        Text(L("已折叠 %@ 条例行活动 · 查看", folded.count)).foregroundStyle(.secondary)
                    }
                }
            }
            .scrollTargetLayout()
            .padding(.horizontal, 20).padding(.bottom, 20)
        }
        .scrollPosition(id: $page.position, anchor: .top)
    }
}

private struct PhaseRow: View {
    let phase: TimelineReview.Phase
    let onSelectSession: (String) -> Void
    @Binding var expanded: Bool

    private var status: (String, String, Color) {
        switch phase.status {
        case "verified": return (L("已验证"), "checkmark.circle.fill", .green)
        case "blocked": return (L("待跟进"), "exclamationmark.circle.fill", .orange)
        case "active": return (L("进行中"), "clock.fill", .accentColor)
        default: return (L("待验证"), "circle.dotted", .secondary)
        }
    }

    private var metadata: String {
        let sources = phase.sessions.map(\.source).reduce(into: [String]()) { if !$0.contains($1) { $0.append($1) } }
        var parts = [sources.joined(separator: "、"), L("%@ 个会话", phase.sessions.count)]
        if phase.tokens > 0 { parts.append("\(MarroFormat.tokens(phase.tokens)) Token") }
        return parts.joined(separator: "  ·  ")
    }

    var body: some View {
        HStack(alignment: .top, spacing: 12) {
            VStack(alignment: .trailing, spacing: 3) {
                Text(clock(phase.start)).fontWeight(.medium)
                Text(clock(phase.end)).foregroundStyle(.secondary)
            }.monospacedDigit().frame(width: 44, alignment: .trailing)
            VStack(spacing: 5) {
                Image(systemName: status.1).foregroundStyle(status.2)
                Rectangle().fill(.quaternary).frame(width: 1)
            }.frame(width: 16)
            VStack(alignment: .leading, spacing: 7) {
                HStack(alignment: .firstTextBaseline) {
                    Text(phase.title).font(.headline).lineLimit(2).textSelection(.enabled)
                    Spacer(minLength: 4)
                    Text(status.0).font(.callout.weight(.medium)).foregroundStyle(status.2).fixedSize()
                }
                if !phase.summary.isEmpty {
                    Text(phase.summary).lineSpacing(2).textSelection(.enabled)
                }
                HStack(spacing: 6) {
                    Label(phase.steps.first?.project ?? "", systemImage: "folder")
                        .lineLimit(1).truncationMode(.middle)
                    Text("·")
                    Text(metadata).lineLimit(2).help(metadata)
                    if phase.ai { Image(systemName: "sparkles").help(L("AI 归纳")) }
                }.font(.caption).foregroundStyle(.secondary)
                HStack {
                    Button {
                        expanded.toggle()
                    } label: {
                        Label(expanded ? L("收起过程") : L("展开过程"), systemImage: expanded ? "chevron.down" : "chevron.right")
                    }.buttonStyle(.borderless).foregroundStyle(.secondary)
                    Spacer()
                    if phase.sessions.count == 1, let step = phase.sessions.first {
                        Button(L("查看会话")) { onSelectSession(step.session) }
                    } else {
                        Menu(L("查看会话 (%@)", phase.sessions.count)) {
                            ForEach(phase.sessions) { step in
                                Button("\(clock(step.start))  \(step.source)  \(step.intent.prefix(20))") { onSelectSession(step.session) }
                            }
                        }.fixedSize()
                    }
                }.controlSize(.small).font(.callout)
                if expanded {
                    ForEach(phase.steps) { step in
                        StepRow(step: step, onSelectSession: onSelectSession)
                    }
                }
            }.frame(maxWidth: .infinity, alignment: .leading).padding(.bottom, 22)
        }
    }
}

private struct StepRow: View {
    let step: TimelineReview.Step
    let onSelectSession: (String) -> Void

    private var evidence: String {
        var parts = [step.source]
        if step.tools > 0 { parts.append(L("%@ 次工具调用", step.tools)) }
        if let files = step.files { parts.append(files.prefix(3).joined(separator: "、")) }
        if step.commits > 0 { parts.append(L("%@ 次提交", step.commits)) }
        if step.failed { parts.append(step.test == "failed" ? L("测试失败") : L("操作异常")) }
        else if step.test == "passed" { parts.append(L("测试通过")) }
        return parts.joined(separator: " · ")
    }

    var body: some View {
        HStack(alignment: .firstTextBaseline, spacing: 10) {
            Text(clock(step.start)).monospacedDigit().foregroundStyle(.secondary)
            VStack(alignment: .leading, spacing: 3) {
                Text(step.intent).lineLimit(3).textSelection(.enabled)
                Text(evidence).font(.caption).foregroundStyle(.secondary).lineLimit(2)
            }
            Spacer()
            Button { onSelectSession(step.session) } label: {
                Image(systemName: "arrow.up.right.square")
            }.buttonStyle(.borderless).help(L("查看会话"))
        }.font(.callout).padding(.vertical, 6)
    }
}
