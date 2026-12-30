import Foundation

/// Reads a time by RFC 3339, with as many digits after the seconds as somebody likes. Nil when it isn't one.
func moment(_ text: String?) -> Date? {
    let form =
        /(\d{4})-(\d\d)-(\d\d)[Tt](\d\d):(\d\d):(\d\d)(?:\.(\d{1,18}))?(?:[Zz]|([+-])(\d\d):(\d\d))/
    guard let text, let found = text.wholeMatch(of: form)?.output,
        let year = Int(found.1), let month = Int(found.2), let day = Int(found.3),
        let hour = Int(found.4), let minute = Int(found.5), let second = Int(found.6)
    else { return nil }
    var calendar = Calendar(identifier: .gregorian)
    calendar.timeZone = .gmt
    let parts = DateComponents(year: year, month: month, day: day, hour: hour, minute: minute, second: second)
    guard (1...12).contains(month), hour < 24, minute < 60, second < 61, let date = calendar.date(from: parts),
        // The calendar takes 30 February for 2 March.
        calendar.component(.day, from: date) == day || second == 60
    else { return nil }
    let fraction = found.7.flatMap { Double("0." + $0) } ?? 0
    let offset = ((found.9.flatMap { Double($0) } ?? 0) * 60 + (found.10.flatMap { Double($0) } ?? 0)) * 60
    return date.addingTimeInterval(fraction + (found.8 == "-" ? offset : -offset))
}
