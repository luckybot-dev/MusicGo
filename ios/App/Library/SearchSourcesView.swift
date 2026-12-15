import MusicGoKit
import SwiftUI

/// 外部搜歌来源：在歌曲的 ··· 里去这些平台搜同一首。只存在本机。
struct SearchSourcesView: View {
    let preferences: SearchPreferences

    /// 正在编辑的来源；新加的没有原来的编号。
    private struct Draft: Identifiable {
        var original: SearchSource?
        var id: String { original?.id ?? "new" }
    }

    @State private var draft: Draft?
    @State private var isConfirmingReset = false

    var body: some View {
        List {
            Section {
                ForEach(preferences.sources) { source in
                    Button {
                        preferences.prefer(source.id)
                    } label: {
                        HStack {
                            VStack(alignment: .leading, spacing: 2) {
                                Text(source.name)
                                Text(source.urlTemplate)
                                    .font(.caption)
                                    .foregroundStyle(.secondary)
                                    .lineLimit(1)
                                    .truncationMode(.middle)
                            }
                            Spacer()
                            if source.id == preferences.preferredID {
                                Image(systemName: "checkmark").foregroundStyle(.tint)
                            }
                        }
                    }
                    .tint(.primary)
                    .accessibilityAddTraits(source.id == preferences.preferredID ? .isSelected : [])
                    .swipeActions {
                        if preferences.sources.count > 1 {
                            Button("删除", systemImage: "trash", role: .destructive) {
                                preferences.update(preferences.sources.filter { $0.id != source.id })
                            }
                        }
                        Button("编辑", systemImage: "pencil") { draft = Draft(original: source) }
                    }
                }
                .onMove { from, to in
                    var sources = preferences.sources
                    sources.move(fromOffsets: from, toOffset: to)
                    preferences.update(sources)
                }
            } header: {
                Text("点选设为默认，默认的排在菜单最前面")
            } footer: {
                Text("左滑编辑或删除，右上角「编辑」调整顺序。网址里用 %s 代表歌名。")
            }
            Section {
                Button("添加来源", systemImage: "plus") { draft = Draft(original: nil) }
                Button("恢复默认的 5 个平台", systemImage: "arrow.counterclockwise") { isConfirmingReset = true }
            }
        }
        .navigationTitle("外部搜歌来源")
        .toolbar { EditButton() }
        .confirmationDialog("恢复默认的 5 个平台？", isPresented: $isConfirmingReset, titleVisibility: .visible) {
            Button("恢复默认", role: .destructive) { preferences.reset() }
        } message: {
            Text("自己加的来源会被删掉。")
        }
        .sheet(item: $draft) { draft in
            SearchSourceForm(original: draft.original) { name, template in
                if let original = draft.original {
                    preferences.update(
                        preferences.sources.map {
                            $0.id == original.id ? SearchSource(id: $0.id, name: name, urlTemplate: template, builtin: $0.builtin) : $0
                        })
                } else {
                    let id = SearchSource.newID(existing: preferences.sources)
                    preferences.update(preferences.sources + [SearchSource(id: id, name: name, urlTemplate: template)])
                }
            }
        }
    }
}

private struct SearchSourceForm: View {
    let original: SearchSource?
    /// 名称和网址模板，都检查过了。
    let onSave: (String, String) -> Void

    @Environment(\.dismiss) private var dismiss
    @State private var name: String
    @State private var template: String
    @State private var problem: String?

    init(original: SearchSource?, onSave: @escaping (String, String) -> Void) {
        self.original = original
        self.onSave = onSave
        _name = State(initialValue: original?.name ?? "")
        _template = State(initialValue: original?.urlTemplate ?? "")
    }

    private var example: URL? {
        let text = template.trimmingCharacters(in: .whitespaces)
        guard SearchSource.problem(in: text) == nil else { return nil }
        return SearchSource(id: "", name: "", urlTemplate: text).url(query: "周杰伦 晴天")
    }

    var body: some View {
        NavigationStack {
            Form {
                Section {
                    TextField("名称，如：酷狗音乐 / Bandcamp", text: $name)
                    TextField("搜索网址，如：https://example.com/search?q=%s", text: $template, axis: .vertical)
                        .keyboardType(.URL)
                        .textInputAutocapitalization(.never)
                        .autocorrectionDisabled()
                } footer: {
                    if let problem {
                        Text(problem).foregroundStyle(.red)
                    } else if let example {
                        Text("示例：\(example.absoluteString)")
                    } else {
                        Text("在平台上随便搜一首歌，把地址栏里的歌名换成 %s。")
                    }
                }
            }
            .navigationTitle(original == nil ? "添加来源" : "编辑来源")
            .navigationBarTitleDisplayMode(.inline)
            .toolbar {
                ToolbarItem(placement: .cancellationAction) { Button("取消") { dismiss() } }
                ToolbarItem(placement: .confirmationAction) { Button(original == nil ? "添加" : "保存", action: save) }
            }
            .onChange(of: name) { problem = nil }
            .onChange(of: template) { problem = nil }
        }
    }

    private func save() {
        let name = name.trimmingCharacters(in: .whitespaces)
        let template = template.trimmingCharacters(in: .whitespacesAndNewlines)
        if name.isEmpty {
            problem = "请输入搜索来源名称（例如：酷狗音乐）"
            return
        }
        if let problem = SearchSource.problem(in: template) {
            self.problem = problem
            return
        }
        onSave(String(name.prefix(SearchSource.maxNameLength)), template)
        dismiss()
    }
}
