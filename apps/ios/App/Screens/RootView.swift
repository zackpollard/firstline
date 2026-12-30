import FirstlineKit
import SwiftUI

struct RootView: View {
    @Environment(Pager.self) private var pager

    var body: some View {
        @Bindable var pager = pager
        // Not a Group: the sheet has to stay while the screen behind it changes, right after pairing.
        ZStack {
            if pager.servers.isEmpty {
                WelcomeView()
            } else {
                TabView {
                    NavigationStack { PagesView() }
                        .tabItem { Label(Words.pages, systemImage: "bell") }
                    NavigationStack { PhoneView() }
                        .tabItem { Label(Words.thisPhone, systemImage: "iphone") }
                        .badge(pager.inTheWay.count)
                }
            }
        }
        .tint(Color.look(.ink))
        .onOpenURL { pager.sheet = .opened($0) }
        .sheet(item: $pager.sheet) { sheet in
            NavigationStack { PairView(sheet: sheet) }
                .tint(Color.look(.ink))
                .interactiveDismissDisabled()
        }
        .preferredColorScheme(demoLook)
    }

    /// The tests can't switch the simulator to dark on every computer, so the demo does it by itself.
    private var demoLook: ColorScheme? {
        pager.isDemo && ProcessInfo.processInfo.arguments.contains("-dark") ? .dark : nil
    }
}

struct WelcomeView: View {
    @Environment(Pager.self) private var pager

    var body: some View {
        Screen {
            Image("Mark").resizable().scaledToFit().frame(width: 56, height: 56).accessibilityHidden(true)
            Text(Words.welcomeTitle).font(.sign(38, .largeTitle)).accessibilityAddTraits(.isHeader)
            Text(Words.welcome).foregroundStyle(Color.look(.ink2))
            Line()
            ForEach(Array(Words.howToPair.enumerated()), id: \.offset) { index, step in
                HStack(alignment: .firstTextBaseline, spacing: 16) {
                    Text(verbatim: "\(index + 1)").font(.sign(24, .title2)).foregroundStyle(Color.look(.ink3))
                    Text(step)
                }
                .accessibilityElement(children: .combine)
            }
            Button(Words.scan) { pager.sheet = PairingSheet() }
                .buttonStyle(LookButton(look: .primary, wide: true))
        }
    }
}
