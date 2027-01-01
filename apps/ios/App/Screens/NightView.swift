import FirstlineKit
import SwiftUI

/// Everything that would keep somebody asleep, and how to try it.
struct NightView: View {
    @Environment(Pager.self) private var pager

    var body: some View {
        Screen {
            // All of them, also what was put aside.
            ForEach(pager.obstacles) { ObstacleView(obstacle: $0, canLeave: false) }
            if pager.obstacles.isEmpty {
                HStack(alignment: .firstTextBaseline, spacing: 10) {
                    Sign("checkmark.circle.fill", .okText)
                    Text(Words.nothingInTheWay)
                }
            }
            if pager.settings?.critical != .on {
                // Nothing on the phone tells whether these two are so.
                if !pager.here.criticalAllowed { advice(Words.silentTitle, Words.silentMeaning) }
                advice(Words.focusAdviceTitle, Words.focusAdvice)
            }
            Heading(Words.tryIt)
            Text(Words.tryItMeaning)
            ForEach(pager.servers) { pairing in
                if pager.servers.count > 1 { Text(pairing.server.shown).font(.headline) }
                TestView(pairing: pairing)
            }
            Text(Words.deepSleep).foregroundStyle(Color.look(.ink2))
        }
        .navigationTitle(Words.night)
        .navigationBarTitleDisplayMode(.inline)
    }

    private func advice(_ title: String, _ meaning: String) -> some View {
        VStack(alignment: .leading, spacing: 12) {
            Heading(title)
            Text(meaning).foregroundStyle(Color.look(.ink2))
        }
    }
}

struct ObstacleView: View {
    @Environment(Pager.self) private var pager
    let obstacle: Obstacle
    var canLeave = true

    var body: some View {
        Box(tone: obstacle.canBePutAside ? .warn : .bad, title: obstacle.title) {
            Text(obstacle.meaning)
            Buttons {
                Button(obstacle.button == .ask ? Words.allow : Words.openSettings) {
                    Task { await pager.solve(obstacle) }
                }
                .buttonStyle(LookButton(look: obstacle.canBePutAside ? .plain : .primary))
                if canLeave, obstacle.canBePutAside {
                    Button(Words.putAside) { pager.putAside(obstacle.id) }.buttonStyle(LookButton())
                }
            }
        }
    }
}

enum Tone { case warn, bad }

/// Something that people have to notice.
struct Box<Content: View>: View {
    let tone: Tone
    let title: String
    @ViewBuilder let content: Content

    var body: some View {
        VStack(alignment: .leading, spacing: 10) {
            HStack(alignment: .firstTextBaseline, spacing: 8) {
                Sign(tone == .bad ? "xmark.octagon.fill" : "exclamationmark.triangle.fill", tone == .bad ? .bad : .warn)
                Text(title).font(.headline).accessibilityAddTraits(.isHeader)
            }
            content
        }
        .padding(14)
        .frame(maxWidth: .infinity, alignment: .leading)
        .background(Color.look(tone == .bad ? .badSoft : .warnSoft), in: RoundedRectangle(cornerRadius: 4))
    }
}
