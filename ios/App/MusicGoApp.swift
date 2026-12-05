import MusicGoKit
import SwiftUI

@main
struct MusicGoApp: App {
    @State private var session = CredentialStore.load().map { RoomSession(link: $0) }

    var body: some Scene {
        WindowGroup {
            if let session {
                RoomView(session: session) {
                    session.stop()
                    CredentialStore.clear()
                    self.session = nil
                }
            } else {
                LoginView { link in
                    CredentialStore.save(link)
                    session = RoomSession(link: link)
                }
            }
        }
    }
}
