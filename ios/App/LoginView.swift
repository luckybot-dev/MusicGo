import MusicGoKit
import SwiftUI

struct LoginView: View {
    let onLogin: (EntryLink) -> Void

    @State private var text = ""
    @State private var problem: String?
    @State private var checking = false

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("https://…/rooms/…#token=…", text: $text)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                        .keyboardType(.URL)
                        .submitLabel(.go)
                        .onSubmit(login)
                        .accessibilityIdentifier("entry-link")
                } header: {
                    Text("进入链接")
                } footer: {
                    if let problem {
                        Text(problem).foregroundStyle(.red)
                    } else {
                        Text("粘贴 MusicGo 房间的完整链接。链接里有你的登录凭据，不要发给别人。")
                    }
                }
                Section {
                    Button(action: login) {
                        HStack {
                            Text("进入房间")
                            if checking {
                                Spacer()
                                ProgressView()
                            }
                        }
                    }
                    .disabled(text.isEmpty || checking)
                    .accessibilityIdentifier("enter-room")
                }
            }
            .navigationTitle("MusicGo")
        }
    }

    private func login() {
        guard !checking else { return }
        problem = nil
        checking = true
        Task {
            defer { checking = false }
            do {
                let link = try EntryLink(text)
                _ = try await APIClient(link: link).room()
                onLogin(link)
            } catch {
                problem = error.localizedDescription
            }
        }
    }
}
