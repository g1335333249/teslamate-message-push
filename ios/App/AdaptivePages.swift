import SwiftUI

// Measure the available window (including iPad split view), not the device.
private func usesColumns(_ size: CGSize, _ type: DynamicTypeSize) -> Bool {
    size.width >= 635 && size.width > size.height && !type.isAccessibilitySize
}

struct AdaptivePage<Leading: View, Trailing: View>: View {
    @Environment(\.dynamicTypeSize) private var type
    @ViewBuilder let leading: () -> Leading
    @ViewBuilder let trailing: () -> Trailing

    var body: some View {
        GeometryReader { proxy in
            let wide = usesColumns(proxy.size, type)
            let layout = wide ? AnyLayout(HStackLayout(alignment: .top, spacing: 14))
                              : AnyLayout(VStackLayout(spacing: 16))
            ScrollView {
                layout {
                    VStack(spacing: 14, content: leading).frame(maxWidth: .infinity)
                    VStack(spacing: 14, content: trailing).frame(maxWidth: .infinity)
                }
                .padding(wide ? 10 : 16)
                .frame(maxWidth: wide ? 1200 : 740)
                .frame(maxWidth: .infinity)
            }
        }
    }
}

struct AdaptiveList<Leading: View, Trailing: View>: View {
    @Environment(\.dynamicTypeSize) private var type
    @ViewBuilder let leading: () -> Leading
    @ViewBuilder let trailing: () -> Trailing

    var body: some View {
        GeometryReader { proxy in
            if usesColumns(proxy.size, type) {
                HStack(spacing: 0) {
                    List(content: leading).contentMargins(.horizontal, 10, for: .scrollContent)
                    Divider()
                    List(content: trailing).contentMargins(.horizontal, 10, for: .scrollContent)
                }
            } else {
                List {
                    leading()
                    trailing()
                }
            }
        }
    }
}
