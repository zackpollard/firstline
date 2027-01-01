import FirstlineKit
import SwiftUI
import UIKit

// Firstline's look, as in web/src/app.css: flat, square, strong lines above headings, and orange only for what needs
// somebody. Text uses the phone's own font in the size that the person chose.

extension Color {
    static func look(_ colour: Palette) -> Color {
        Color(uiColor: UIColor { UIColor(hex: $0.userInterfaceStyle == .dark ? colour.dark : colour.light) })
    }
}

extension UIColor {
    fileprivate convenience init(hex: UInt32) {
        let part = { (shift: UInt32) in CGFloat(hex >> shift & 0xff) / 255 }
        self.init(red: part(16), green: part(8), blue: part(0), alpha: 1)
    }
}

extension Font {
    /// The narrow letters of the console's headings.
    static func sign(_ size: CGFloat, _ style: TextStyle) -> Font {
        .custom("BarlowCondensed-SemiBold", size: size, relativeTo: style)
    }
}

struct LookButton: ButtonStyle {
    enum Look {
        /// Once on a screen at most.
        case primary
        case plain
        /// For what Firstline needs from a person, and nothing else.
        case call
    }

    var look = Look.plain
    var wide = false
    @Environment(\.isEnabled) private var enabled

    private var text: Palette {
        switch look {
        case .primary: .ground
        case .plain: .ink
        case .call: .onCall
        }
    }

    private var ground: Palette {
        switch look {
        case .primary: .ink
        case .plain: .surface
        case .call: .call
        }
    }

    func makeBody(configuration: Configuration) -> some View {
        configuration.label
            .font(.body.weight(.semibold))
            .multilineTextAlignment(.center)
            .padding(.horizontal, 16)
            .padding(.vertical, 10)
            .frame(maxWidth: wide ? .infinity : nil, minHeight: 46)
            .foregroundStyle(Color.look(text))
            .background(Color.look(ground), in: RoundedRectangle(cornerRadius: 4))
            .overlay {
                if look == .plain { RoundedRectangle(cornerRadius: 4).strokeBorder(Color.look(.lineStrong)) }
            }
            .opacity(configuration.isPressed ? 0.7 : enabled ? 1 : 0.5)
            .contentShape(Rectangle())
    }
}

/// A heading under a strong line.
struct Heading: View {
    let text: String

    init(_ text: String) { self.text = text }

    var body: some View {
        VStack(alignment: .leading, spacing: 12) {
            Rectangle().fill(Color.look(.ink)).frame(height: 2).accessibilityHidden(true)
            Text(text)
                .font(.sign(24, .title2))
                .foregroundStyle(Color.look(.ink))
                .accessibilityAddTraits(.isHeader)
        }
    }
}

struct Line: View {
    var body: some View { Rectangle().fill(Color.look(.line)).frame(height: 1).accessibilityHidden(true) }
}

/// Buttons beside each other, or below each other when the text is too large for that.
struct Buttons<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        ViewThatFits(in: .horizontal) {
            HStack(spacing: 12) { content }
            VStack(alignment: .leading, spacing: 12) { content }
        }
    }
}

/// A picture that says the same as the text beside it, so a screen reader leaves it out.
struct Sign: View {
    let name: String
    let colour: Palette

    init(_ name: String, _ colour: Palette) { (self.name, self.colour) = (name, colour) }

    var body: some View {
        Image(systemName: name).foregroundStyle(Color.look(colour)).accessibilityHidden(true)
    }
}

/// A screen that scrolls, with the console's ground behind it.
struct Screen<Content: View>: View {
    @ViewBuilder let content: Content

    var body: some View {
        ScrollView {
            VStack(alignment: .leading, spacing: 20) { content }
                .frame(maxWidth: 640, alignment: .leading)
                .frame(maxWidth: .infinity)
                .padding(16)
        }
        .foregroundStyle(Color.look(.ink))
        .background(Color.look(.ground))
    }
}
