import AVFoundation
import FirstlineKit
import SwiftUI
import UIKit
import Vision
import VisionKit

/// Pairing, step by step. Nothing goes to a server before somebody has seen its name and agreed.
struct PairView: View {
    private enum Step: Equatable {
        case scan
        case type
        case agree(PairingLink)
        /// Notifications aren't allowed, so there's nothing to pair for.
        case blocked(PairingLink)
        case pairing(PairingLink)
        case testing(Pairing)
        case arrived(Pairing)
        case nothing(Pairing, String)
        case failed(String, PairingLink?)
    }

    @Environment(Pager.self) private var pager
    @Environment(\.dismiss) private var dismiss
    @State private var step: Step
    @State private var address = ""
    @State private var code = ""
    @State private var wrong: String?
    @State private var name = UIDevice.current.name
    @State private var quiet = false

    init(sheet: PairingSheet) {
        let step: Step = sheet.link.map { .agree($0) } ?? sheet.problem.map { .failed($0, nil) } ?? .scan
        _step = State(initialValue: step)
    }

    var body: some View {
        Screen {
            switch step {
            case .scan: scan
            case .type: type
            case .agree(let link): agree(link)
            case .blocked(let link):
                title(Words.offTitle)
                Text(Words.needsNotifications)
                primary(Words.openSettings) { await pager.openSettings() }
                plain(Words.tryAgain) { await start(link) }
            case .pairing: working(Words.pairing)
            case .testing: working(Words.waitingForTest)
            case .arrived(let pairing): arrived(pairing)
            case .nothing(let pairing, let why):
                title(Words.nothingArrived)
                Text(why)
                obstacles
                primary(Words.sendTest) { await test(pairing) }
                plain(Words.done) { dismiss() }
            case .failed(let why, let link):
                title(why)
                if let link { primary(Words.tryAgain) { await start(link) } }
                plain(Words.newCode) { step = .scan }
            }
        }
        .navigationBarTitleDisplayMode(.inline)
        .toolbar {
            ToolbarItem(placement: .cancellationAction) {
                if canCancel { Button(Words.cancel) { dismiss() } }
            }
        }
        // The screen changes under somebody who can't see it, so the reader starts again at its top.
        .onChange(of: step) { UIAccessibility.post(notification: .screenChanged, argument: nil) }
    }

    /// Not between the server's answer and the test, or somebody believes that nothing was paired.
    private var canCancel: Bool {
        switch step {
        case .pairing, .testing, .arrived, .nothing: false
        default: true
        }
    }

    // MARK: The code

    @ViewBuilder private var scan: some View {
        title(Words.scan)
        ScannerView { read($0) }
        if let wrong { Text(wrong).foregroundStyle(Color.look(.badText)) }
        plain(Words.type) { (step, wrong) = (.type, nil) }
    }

    @ViewBuilder private var type: some View {
        title(Words.type)
        Text(Words.typeHint).foregroundStyle(Color.look(.ink2))
        typed(Words.address, $address)
        typed(Words.code, $code)
        if let wrong { Text(wrong).foregroundStyle(Color.look(.badText)) }
        primary(Words.next) { read(address, code) }
        plain(Words.scan) { (step, wrong) = (.scan, nil) }
    }

    private func typed(_ label: String, _ text: Binding<String>) -> some View {
        VStack(alignment: .leading, spacing: 6) {
            Text(label).font(.headline).accessibilityHidden(true)
            field(label, text)
                .textInputAutocapitalization(.never)
                .autocorrectionDisabled()
                .keyboardType(.URL)
        }
    }

    /// What the camera sees is a whole link.
    private func read(_ address: String, _ code: String = "") {
        do throws(PairingLink.Refused) {
            (step, wrong) = (.agree(try PairingLink(address: address, code: code)), nil)
        } catch {
            let words = Words.refused(error)
            // The camera sees the same code many times a second.
            if wrong != words { UIAccessibility.post(notification: .announcement, argument: words) }
            wrong = words
        }
    }

    // MARK: Agreeing

    @ViewBuilder private func agree(_ link: PairingLink) -> some View {
        title(Words.pairQuestion(link.server.shown))
        if let already = pager.servers.first(where: { $0.server == link.server }) {
            Text(Words.pairedAlready(already.owner)).font(.headline)
        }
        Text(Words.pairWarning).foregroundStyle(Color.look(.ink2))
        VStack(alignment: .leading, spacing: 6) {
            Text(Words.phoneName).font(.headline).accessibilityHidden(true)
            field(Words.phoneName, $name)
            Text(Words.phoneNameHint).font(.subheadline).foregroundStyle(Color.look(.ink3))
        }
        primary(Words.getPages) { await start(link) }
    }

    private func start(_ link: PairingLink) async {
        await pager.askForNotifications()
        guard pager.settings?.isVisible == true else { return step = .blocked(link) }
        step = .pairing(link)
        do {
            await test(try await pager.pair(link, name: name))
        } catch let failed as Pairer.Failed {
            step = .failed(failed.message, failed.newCode ? nil : link)
        } catch {
            step = .failed(Words.phoneLocked, link)
        }
    }

    private func test(_ pairing: Pairing) async {
        step = .testing(pairing)
        step = await pager.test(pairing).map { .nothing(pairing, $0) } ?? .arrived(pairing)
    }

    // MARK: Afterwards

    @ViewBuilder private func arrived(_ pairing: Pairing) -> some View {
        title(Words.works)
        Text(Words.wasItLoud)
        if quiet {
            obstacles
            if pager.settings?.critical != .on {
                Text(Words.silentMeaning)
                Text(Words.focusAdvice)
            }
            primary(Words.sendTest) { await test(pairing) }
            plain(Words.done) { dismiss() }
        } else {
            primary(Words.yes) { dismiss() }
            plain(Words.no) { quiet = true }
            obstacles
        }
    }

    private var obstacles: some View {
        ForEach(pager.obstacles) { ObstacleView(obstacle: $0, canLeave: false) }
    }

    // MARK: Parts

    private func title(_ text: String) -> some View {
        Text(text).font(.sign(30, .title)).accessibilityAddTraits(.isHeader)
    }

    private func working(_ text: String) -> some View {
        HStack(spacing: 12) {
            ProgressView()
            Text(text).font(.headline)
        }
        .accessibilityElement(children: .combine)
    }

    private func field(_ label: String, _ text: Binding<String>) -> some View {
        TextField(label, text: text)
            .padding(12)
            .frame(minHeight: 46)
            .background(Color.look(.surface), in: RoundedRectangle(cornerRadius: 4))
            .overlay { RoundedRectangle(cornerRadius: 4).strokeBorder(Color.look(.lineStrong)) }
    }

    private func primary(_ text: String, _ action: @escaping () async -> Void) -> some View {
        Button(text) { Task { await action() } }.buttonStyle(LookButton(look: .primary, wide: true))
    }

    private func plain(_ text: String, _ action: @escaping () async -> Void) -> some View {
        Button(text) { Task { await action() } }.buttonStyle(LookButton(wide: true))
    }
}

/// The camera, or why there's none.
struct ScannerView: View {
    let found: (String) -> Void
    @State private var allowed: Bool?

    var body: some View {
        Group {
            if allowed == true, DataScannerViewController.isSupported, DataScannerViewController.isAvailable {
                Scanner(found: found)
                    .frame(height: 320)
                    .clipShape(RoundedRectangle(cornerRadius: 4))
                    .accessibilityLabel(Words.scan)
            } else if let allowed {
                Text(allowed ? Words.noCamera : Words.cameraRefused)
            }
        }
        .task { allowed = await AVCaptureDevice.requestAccess(for: .video) }
    }
}

private struct Scanner: UIViewControllerRepresentable {
    let found: (String) -> Void

    func makeUIViewController(context: Context) -> DataScannerViewController {
        let scanner = DataScannerViewController(
            recognizedDataTypes: [.barcode(symbologies: [.qr])], isHighlightingEnabled: true)
        scanner.delegate = context.coordinator
        try? scanner.startScanning()
        return scanner
    }

    func updateUIViewController(_ scanner: DataScannerViewController, context: Context) {}

    static func dismantleUIViewController(_ scanner: DataScannerViewController, coordinator: Coordinator) {
        scanner.stopScanning()
    }

    func makeCoordinator() -> Coordinator { Coordinator(found) }

    final class Coordinator: NSObject, DataScannerViewControllerDelegate {
        private let found: (String) -> Void

        init(_ found: @escaping (String) -> Void) { self.found = found }

        func dataScanner(
            _ scanner: DataScannerViewController, didAdd added: [RecognizedItem], allItems: [RecognizedItem]
        ) {
            for case .barcode(let code) in added {
                if let text = code.payloadStringValue { found(text) }
            }
        }
    }
}
