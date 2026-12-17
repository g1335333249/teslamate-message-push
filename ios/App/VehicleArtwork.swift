import SwiftUI

// The index is persisted in VehicleProfile. Keep the original white/blue/red/gray/black order.
enum VehicleFinish: Int, CaseIterable {
    case pearl, glacier, ultraRed, stealth, diamond

    var title: String {
        switch self {
        case .pearl: return "珍珠白"
        case .glacier: return "冰河蓝"
        case .ultraRed: return "烈焰红"
        case .stealth: return "隐形灰"
        case .diamond: return "钻石黑"
        }
    }

    var asset: String {
        switch self {
        case .pearl: return "ModelYL-PPSW"
        case .glacier: return "ModelYL-PB01"
        case .ultraRed: return "ModelYL-PR01"
        case .stealth: return "ModelYL-PN01"
        case .diamond: return "ModelYL-PX02"
        }
    }
}

struct VehicleArtwork: View, Equatable {
    let finish: VehicleFinish

    var body: some View {
        // All five original transparent 1440 × 810 renders use the same framing.
        // Centre on the vehicle, leaving space for the tyres and ground shadow.
        Color.clear
            .aspectRatio(900.0 / 400, contentMode: .fit)
            .overlay {
                GeometryReader { geometry in
                    let scale = geometry.size.width / 900
                    Image(finish.asset)
                        .renderingMode(.original)
                        .resizable()
                        .interpolation(.high)
                        .frame(width: 1440 * scale, height: 810 * scale)
                        .position(x: 432 * scale, y: 213 * scale)
                }
            }
            .clipped()
            .background {
                Ellipse()
                    .fill(Color.white.opacity(finish == .diamond || finish == .stealth ? 0.25 : 0.11))
                    .scaleEffect(x: 0.82, y: 0.7)
                    .blur(radius: 27)
            }
            .accessibilityElement(children: .ignore)
            .accessibilityLabel("Model Y L · " + finish.title)
    }
}
