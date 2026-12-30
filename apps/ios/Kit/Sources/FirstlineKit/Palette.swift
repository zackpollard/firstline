/// The colours of the console, light and dark. A test compares them with web/src/app.css.
///
/// `call`, the orange, means "this needs you". Nothing else is orange.
public enum Palette: String, CaseIterable, Sendable {
    case ground, surface, sunken, line, ink
    case lineStrong = "line-strong"
    case ink2 = "ink-2"
    case ink3 = "ink-3"
    case call
    case onCall = "on-call"
    case okText = "ok-text"
    case warn
    case warnText = "warn-text"
    case warnSoft = "warn-soft"
    case bad
    case badText = "bad-text"
    case badSoft = "bad-soft"

    /// 0xRRGGBB
    public var light: UInt32 { both.0 }
    public var dark: UInt32 { both.1 }

    private var both: (UInt32, UInt32) {
        switch self {
        case .ground: (0xf1f3f3, 0x111517)
        case .surface: (0xffffff, 0x1a2023)
        case .sunken: (0xe5e9e9, 0x0b0e0f)
        case .line: (0xd0d7d8, 0x2b3438)
        case .lineStrong: (0x818d91, 0x5f6d72)
        case .ink: (0x12181a, 0xebefef)
        case .ink2: (0x414c50, 0xb4bfc1)
        case .ink3: (0x576367, 0x93a0a4)
        case .call: (0xcf430d, 0xf4611c)
        case .onCall: (0xffffff, 0x190a02)
        case .okText: (0x0a6557, 0x67cdbb)
        case .warn: (0xdd9d00, 0xebb020)
        case .warnText: (0x6f4c00, 0xf2c658)
        case .warnSoft: (0xf7e6b8, 0x382c0b)
        case .bad: (0xb90f42, 0xea3f68)
        case .badText: (0xa30c39, 0xff90a8)
        case .badSoft: (0xf7d9e1, 0x431626)
        }
    }
}
