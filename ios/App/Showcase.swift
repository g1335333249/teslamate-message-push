#if DEBUG
import Foundation

// Used only for screenshots on an isolated CI simulator. No password or network access.
enum Showcase {
    static let overview = Overview(connected: true, cars: [
        Vehicle(id: 1, name: "Model Y", state: "online", offline: false, battery: 82, range: 421,
                km: 12862, speed: 0, inside: 23.5, outside: 17.0, sentry: true, locked: true,
                batteryAt: "2026-12-16T09:41:00+08:00")
    ], now: "2026-12-16T09:41:00+08:00", commands: [], flags: [
        "calendar": true, "batteryCharts": true, "energyCharts": true, "parkingTimeline": true
    ])
    static let week: [WeekDay] = [32.4, 50.7, 21.5, 49.8, 77.5, 33.6, 54.2].enumerated().map { i, km in
        WeekDay(Day: "12/\(10+i)", KM: km, Energy: km * 0.16, Sentry: i % 3)
    }
}
#endif
