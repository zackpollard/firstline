import FirstlineKit
import SwiftUI

/// Where pages come from, and whether this phone is ready for them.
struct PhoneView: View {
    @Environment(Pager.self) private var pager

    var body: some View {
        Screen {
            Heading(Words.night)
            NavigationLink {
                NightView()
            } label: {
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    let count = pager.obstacles.count
                    Sign(
                        count == 0 ? "checkmark.circle.fill" : "exclamationmark.triangle.fill",
                        count == 0 ? .okText : .warn)
                    Text(count == 0 ? Words.nothingInTheWay : Words.inTheWay(count)).multilineTextAlignment(.leading)
                    Spacer()
                    Sign("chevron.right", .ink3)
                }
                .frame(minHeight: 46)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            ForEach(pager.servers) { ServerView(pairing: $0) }
            Line()
            Button(Words.pairAnother) { pager.sheet = PairingSheet() }.buttonStyle(LookButton())
            Text(verbatim: "Firstline \(pager.here.version)").font(.footnote).foregroundStyle(Color.look(.ink3))
        }
        .navigationTitle(Words.thisPhone)
    }
}

struct ServerView: View {
    @Environment(Pager.self) private var pager
    let pairing: Pairing
    @State private var asks = false
    @State private var forgets = false
    @State private var refused: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Heading(pairing.server.shown)
            VStack(alignment: .leading, spacing: 4) {
                Text(Words.pagesFor(pairing.owner)).font(.headline)
                if !pairing.name.isEmpty { Text(Words.called(pairing.name)).foregroundStyle(Color.look(.ink2)) }
                if pairing.urgentOnly { Text(Words.urgentOnly).foregroundStyle(Color.look(.ink2)) }
            }
            if pairing.enabled, pairing.problem.isEmpty, !pairing.isSilent(at: Date()) {
                HStack(alignment: .firstTextBaseline, spacing: 6) {
                    Sign("checkmark.circle.fill", .okText)
                    Text(Words.reached).foregroundStyle(Color.look(.ink2))
                }
            }
            TroubleView(pairing: pairing)
            TestView(pairing: pairing)
            Buttons {
                if let url = pairing.server.url {
                    Button(Words.openConsole) { Task { await pager.open(url) } }.buttonStyle(LookButton())
                }
                Button(Words.unpair) { asks = true }.buttonStyle(LookButton())
            }
            if let refused { Text(refused).foregroundStyle(Color.look(.badText)) }
        }
        .confirmationDialog(Words.unpairQuestion(pairing.server.shown), isPresented: $asks, titleVisibility: .visible) {
            Button(Words.unpair, role: .destructive) { Task { await unpair() } }
        } message: {
            Text(Words.unpairMeaning)
        }
        .alert(Words.unpairQuestion(pairing.server.shown), isPresented: $forgets) {
            Button(Words.forget, role: .destructive) { Task { await pager.forget(pairing) } }
            Button(Words.cancel, role: .cancel) {}
        } message: {
            Text(Words.forgetMeaning(pairing.server.shown))
        }
    }

    private func unpair() async {
        refused = nil
        switch await pager.unpair(pairing) {
        case .done: break
        case .refused(let message): refused = message
        case .noAnswer: forgets = true
        }
    }
}

/// A test on its way.
@MainActor @Observable
final class TestRun {
    enum Step: Equatable {
        case ready
        /// Time to lock the phone.
        case soon
        case waiting
        case arrived
        case failed(String)
    }

    private(set) var step = Step.ready

    func start(_ pairing: Pairing, _ pager: Pager) async {
        guard step != .soon, step != .waiting else { return }
        step = .soon
        // Otherwise iOS puts the app to sleep as soon as the phone is locked.
        let awake = Awake("test")
        try? await Task.sleep(for: .seconds(5))
        step = .waiting
        step = await pager.test(pairing).map { .failed($0) } ?? .arrived
        awake.end()
    }
}

struct TestView: View {
    @Environment(Pager.self) private var pager
    let pairing: Pairing
    @State private var run = TestRun()

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            Button(Words.sendTest) { Task { await run.start(pairing, pager) } }
                .buttonStyle(LookButton())
                .disabled(run.step == .soon || run.step == .waiting)
            switch run.step {
            case .ready: EmptyView()
            case .soon: Text(Words.testComing).font(.headline)
            case .waiting: Text(Words.waitingForTest).foregroundStyle(Color.look(.ink2))
            case .arrived: Text(Words.works).foregroundStyle(Color.look(.okText))
            case .failed(let why): Text(why).foregroundStyle(Color.look(.badText))
            }
        }
    }
}
