import Foundation

// Host-only checks for display logic. No simulator, Bluetooth or credentials.
@main
enum InstrumentChecks {
    static func main() {
        let now: Int64 = 1_800_000_000_000
        let date = Date(timeIntervalSince1970: Double(now) / 1_000)
        let wheels = InstrumentTire.wheels(values: [2.6, nil, 0, 2.8], timestamps: [now - 3_600_000],
                                           warnings: [false, true])
        precondition(wheels.count == 4 && wheels[0].ageLabel(date) == "1 时前")
        precondition(wheels[1].warning && wheels[1].bar == nil && wheels[2].bar == nil)
        precondition(wheels[3].bar == 2.8 && wheels[3].ageLabel(date) == "时间未知")
        let alert = try! JSONDecoder().decode(InstrumentTire.self, from: Data(#"{"bar":null,"at":null,"warning":true,"hard":true}"#.utf8))
        precondition(alert.warning && alert.hard)
        var history = PowerHistory()
        func sample(_ ms: Int64, _ kw: Double?, gap: Bool = false) -> PowerSample {
            PowerSample(time: now + ms, kw: kw, gap: gap)
        }
        history.receive([sample(-61_000, 1), sample(-10_000, 0), sample(-9_000, 8), sample(-9_000, -7),
                         sample(-9_500, 3), sample(-1_000, 2), sample(0, -4), sample(4_000, 7)], bluetooth: true, now: now)
        let lines = history.segments(now: now, bluetooth: true)
        precondition(lines.count == 2 && lines[0].map(\.kw) == [0, -7] && lines[1].count == 2)
        precondition(history.segments(now: now + 61_000, bluetooth: true).isEmpty)
        history.receive([sample(-24_000, 3), sample(-19_000, 2, gap: true), sample(-12_000, -2),
                         sample(-8_000, nil), sample(-2_000, 9)], bluetooth: false, now: now)
        precondition(history.segments(now: now, bluetooth: false).count == 3)
        history.receive([], bluetooth: false, now: now)
        precondition(history.samples.isEmpty)
        print("Instrument checks passed")
    }
}
