import Foundation

extension Finance.Bill {
    func billingEnergy(useAdded: Bool) -> Double? {
        if let Used, Used > 0, !useAdded { return Used }
        if let Added, Added > 0 { return Added }
        return nil
    }
}

enum ChargeCost {
    // Keep decimal precision until the final cent, including half-cent ties.
    static func total(_ input: String, kWh: Double? = nil) -> Double? {
        let text = input.trimmingCharacters(in: .whitespacesAndNewlines)
            .replacingOccurrences(of: ",", with: ".")
        let parts = text.split(separator: ".", omittingEmptySubsequences: false)
        let locale = Locale(identifier: "en_US_POSIX")
        guard !text.isEmpty, text != ".", parts.count <= 2, parts[0].count <= 15,
              parts.count == 1 || parts[1].count <= (kWh == nil ? 2 : 6),
              parts.allSatisfy({ $0.utf8.allSatisfy { (48...57).contains($0) } }),
              var value = Decimal(string: text, locale: locale) else { return nil }
        if let kWh {
            guard kWh.isFinite, kWh > 0, let quantity = Decimal(string: String(kWh), locale: locale) else { return nil }
            value *= quantity
        }
        var rounded = Decimal()
        NSDecimalRound(&rounded, &value, 2, .plain)
        guard rounded >= 0, rounded < 1_000_000_000 else { return nil }
        return NSDecimalNumber(decimal: rounded).doubleValue
    }
}
