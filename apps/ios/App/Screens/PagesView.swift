import FirstlineKit
import SwiftUI

/// The last pages, and above them whatever would keep the next one quiet.
struct PagesView: View {
    @Environment(Pager.self) private var pager

    var body: some View {
        Screen {
            ForEach(pager.inTheWay) { ObstacleView(obstacle: $0) }
            ForEach(pager.servers) { TroubleView(pairing: $0) }
            if pager.pages.isEmpty {
                VStack(alignment: .leading, spacing: 6) {
                    Text(Words.noPages).font(.headline)
                    Text(Words.noPagesMeaning).foregroundStyle(Color.look(.ink2))
                }
                .padding(.vertical, 12)
            }
            LazyVStack(alignment: .leading, spacing: 0) {
                ForEach(pager.pages) { page in
                    PageRow(page: page).padding(.vertical, 14)
                    Line()
                }
            }
        }
        .navigationTitle(Words.pages)
        .refreshable { await pager.opened() }
    }
}

/// Why nothing may come from a server, although everything on this phone is all right.
struct TroubleView: View {
    let pairing: Pairing

    var body: some View {
        if !pairing.enabled {
            box(Words.switchedOff(pairing.server.shown), .bad)
        } else if !pairing.problem.isEmpty {
            box(Words.mayNotArrive + " " + pairing.problem, .bad)
        } else if pairing.isSilent(at: Date()) {
            box(Words.silent(since: pairing.checkedAt.formatted(date: .abbreviated, time: .shortened)), .warn)
        }
    }

    private func box(_ text: String, _ tone: Tone) -> some View {
        Box(tone: tone, title: pairing.server.shown) { Text(text) }
    }
}

struct PageRow: View {
    @Environment(Pager.self) private var pager
    let page: Page

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            NavigationLink {
                PageView(id: page.id)
            } label: {
                VStack(alignment: .leading, spacing: 4) {
                    Text(page.message.title).font(.headline)
                    if page.message == .unreadable {
                        Text(Words.unreadable).foregroundStyle(Color.look(.ink2))
                    } else if !page.message.body.isEmpty {
                        Text(page.message.body).lineLimit(3).foregroundStyle(Color.look(.ink2))
                    }
                    PageFacts(page: page, several: pager.servers.count > 1)
                }
                .multilineTextAlignment(.leading)
                .frame(maxWidth: .infinity, alignment: .leading)
                .contentShape(Rectangle())
            }
            .buttonStyle(.plain)
            AcknowledgeView(page: page)
        }
    }
}

/// When it came, from where, and what became of it.
struct PageFacts: View {
    let page: Page
    let several: Bool

    var body: some View {
        VStack(alignment: .leading, spacing: 2) {
            Text(when).foregroundStyle(Color.look(.ink3))
            if several, let server = page.server { Text(server).foregroundStyle(Color.look(.ink3)) }
            switch page.state {
            case .none: EmptyView()
            case .waiting:
                if page.isWaiting(at: Date()) { state("circle.dotted", .call, Words.waits, .ink) }
            case .acknowledged(let by): state("checkmark.circle.fill", .okText, Words.acknowledged(by: by), .okText)
            case .ended(let message): state("checkmark.circle", .ink3, message, .ink3)
            }
        }
        .font(.subheadline)
    }

    private func state(_ name: String, _ colour: Palette, _ words: String, _ text: Palette) -> some View {
        HStack(alignment: .firstTextBaseline, spacing: 6) {
            Sign(name, colour)
            Text(words).foregroundStyle(Color.look(text))
        }
    }

    private var when: String {
        let form = { (date: Date) in
            date.formatted(date: Calendar.current.isDateInToday(date) ? .omitted : .abbreviated, time: .shortened)
        }
        guard let delay = page.delay else { return form(page.sentAt) }
        let arrived = page.arrivedAt.formatted(date: .omitted, time: .shortened)
        return Words.sent(form(page.sentAt)) + ". " + Words.arrived(arrived, after: delay)
    }
}

/// The button, and what came of pressing it.
struct AcknowledgeView: View {
    @Environment(Pager.self) private var pager
    let page: Page

    var body: some View {
        if pager.acknowledging[page.id] != nil {
            TimelineView(.periodic(from: .now, by: 1)) { time in state(at: time.date) }
        } else {
            state(at: Date())
        }
    }

    @ViewBuilder private func state(at now: Date) -> some View {
        if let pressed = Acknowledging.shown(pager.acknowledging[page.id], page, at: now) {
            HStack(spacing: 10) {
                if !pressed.isDone { ProgressView() }
                Text(pressed.words(at: now)).foregroundStyle(Color.look(pressed.isDone ? .badText : .ink2))
            }
            .accessibilityElement(children: .combine)
            .accessibilityAddTraits(.updatesFrequently)
            if pressed.isDone { button(Words.tryAgain) }
        } else if page.isWaiting(at: now) {
            button(Words.acknowledge)
        }
    }

    private func button(_ words: String) -> some View {
        Button(words) {
            Task { await Acknowledger.shared.press(page, Arrival.Info(page: page.id), notices: false) }
        }
        .buttonStyle(LookButton(look: .call, wide: true))
        // Several of them can be on the screen, so it says which one.
        .accessibilityLabel(Text(verbatim: "\(words): \(page.message.title)"))
    }
}

/// One page with all of its text.
struct PageView: View {
    @Environment(Pager.self) private var pager
    let id: String

    var body: some View {
        Screen {
            if let page = pager.pages.first(where: { $0.id == id }) {
                Text(page.message.title).font(.sign(30, .title)).accessibilityAddTraits(.isHeader)
                PageFacts(page: page, several: pager.servers.count > 1)
                if page.message == .unreadable {
                    Text(Words.unreadable)
                } else if !page.message.body.isEmpty {
                    Text(page.message.body).textSelection(.enabled)
                }
                AcknowledgeView(page: page)
                if pager.address(of: page) != nil {
                    Button(Words.open) { Task { await pager.open(page) } }
                        .buttonStyle(LookButton(wide: true))
                }
            }
        }
        .navigationBarTitleDisplayMode(.inline)
    }
}
