import XCTest

/// 对着真实的服务端走一遍：登录、搜索、点歌、出声、暂停、切歌。
/// 服务端由 scripts/test-server.sh 启动，进入链接经 TEST_RUNNER_MUSICGO_LINK 传入。
@MainActor
final class MusicGoUITests: XCTestCase {
    func testListenTogether() throws {
        continueAfterFailure = false
        let link = try XCTUnwrap(ProcessInfo.processInfo.environment["MUSICGO_LINK"], "缺少 TEST_RUNNER_MUSICGO_LINK")
        let app = XCUIApplication()
        app.launch()

        let field = app.textFields["entry-link"]
        XCTAssertTrue(field.waitForExistence(timeout: 30))
        field.tap()
        field.typeText("not a link\n")
        XCTAssertTrue(app.staticTexts["这不是网页链接，请粘贴以 https:// 开头的完整链接"].waitForExistence(timeout: 10))
        capture("1-login")
        // 提交后键盘收起了，要重新点一下。
        field.tap()
        field.typeText(String(repeating: XCUIKeyboardKey.delete.rawValue, count: 12) + link + "\n")

        XCTAssertTrue(app.staticTexts["现在没有在放歌"].waitForExistence(timeout: 20))

        order("first", in: app)
        let mini = app.buttons["mini-player"]
        XCTAssertTrue(mini.waitForExistence(timeout: 10))
        XCTAssertEqual(mini.label, "first 1")
        order("second", in: app)
        XCTAssertTrue(app.staticTexts["second 1"].waitForExistence(timeout: 10))
        capture("3-room")

        mini.tap()
        let title = app.staticTexts["now-playing-title"]
        XCTAssertTrue(title.waitForExistence(timeout: 10))
        XCTAssertEqual(title.label, "first 1")
        waitForPlayer("正在本机播放", in: app)
        capture("4-player")

        app.buttons["show-lyrics"].tap()
        // 歌词是一整块自绘的画面，读屏的值是正在唱的那一行。
        let lyrics = app.descendants(matching: .any)["lyrics"].firstMatch
        XCTAssertTrue(lyrics.waitForExistence(timeout: 10))
        expectation(for: NSPredicate(format: "value CONTAINS %@", "一起听歌"), evaluatedWith: lyrics)
        waitForExpectations(timeout: 10)
        capture("5-lyrics")
        app.buttons["lyrics-options"].tap()
        let offset = text(containing: "歌词时间", in: app)
        XCTAssertTrue(offset.waitForExistence(timeout: 10))
        capture("6-lyrics-options")
        app.buttons["完成"].tap()
        XCTAssertTrue(offset.waitForNonExistence(timeout: 10))
        app.buttons["show-queue"].tap()
        XCTAssertTrue(app.staticTexts["待播 1 首"].waitForExistence(timeout: 10))

        app.buttons["toggle-pause"].tap()
        waitForPlayer("已暂停", in: app)
        app.buttons["toggle-pause"].tap()
        waitForPlayer("正在本机播放", in: app)

        // 房主也能举手投票；只有一个人在听，一票就切。
        XCTAssertTrue(app.buttons["skip"].exists)
        app.buttons["vote-skip"].tap()
        expectation(for: NSPredicate(format: "label == %@", "second 1"), evaluatedWith: title)
        waitForExpectations(timeout: 10)
        waitForPlayer("正在本机播放", in: app)
        app.buttons["close-player"].tap()
        XCTAssertTrue(title.waitForNonExistence(timeout: 10))

        app.buttons["open-room-info"].tap()
        XCTAssertTrue(text(containing: "邀请码", in: app).waitForExistence(timeout: 10))
        capture("7-room-info")
        app.buttons["房间设置"].tap()
        let name = app.textFields["房间名称"]
        XCTAssertTrue(name.waitForExistence(timeout: 10))
        name.tap()
        name.typeText("2")
        app.buttons["保存"].tap()
        XCTAssertTrue(name.waitForNonExistence(timeout: 10))
        app.buttons["最近播放"].tap()
        XCTAssertTrue(app.staticTexts["first 1"].waitForExistence(timeout: 10))
        app.navigationBars["最近播放"].buttons.firstMatch.tap()
        app.buttons["完成"].tap()

        // 撤回一首待播的歌。
        order("third", in: app)
        let queued = app.staticTexts["third 1"]
        XCTAssertTrue(queued.waitForExistence(timeout: 10))
        // 歌名很短，要在整行上滑。
        app.cells.containing(NSPredicate(format: "label == %@", "third 1")).firstMatch.swipeLeft()
        app.buttons["撤回"].tap()
        XCTAssertTrue(queued.waitForNonExistence(timeout: 10))

        // 重新打开后仍是登录状态。
        app.terminate()
        app.launch()
        XCTAssertTrue(mini.waitForExistence(timeout: 20))
        mini.tap()
        waitForPlayer("正在本机播放", in: app)
    }

    private func order(_ query: String, in app: XCUIApplication) {
        app.buttons["open-search"].tap()
        let search = app.searchFields.firstMatch
        XCTAssertTrue(search.waitForExistence(timeout: 10))
        search.tap()
        search.typeText(query + "\n")
        let result = app.buttons["search-result"].firstMatch
        XCTAssertTrue(result.waitForExistence(timeout: 10))
        if query == "first" { capture("2-search") }
        result.tap()
        expectation(for: NSPredicate(format: "value == %@", "已点"), evaluatedWith: result)
        waitForExpectations(timeout: 10)
        app.buttons["close-search"].tap()
        XCTAssertTrue(search.waitForNonExistence(timeout: 10))
    }

    private func text(containing part: String, in app: XCUIApplication) -> XCUIElement {
        app.staticTexts.matching(NSPredicate(format: "label CONTAINS %@", part)).firstMatch
    }

    private func waitForPlayer(_ text: String, in app: XCUIApplication) {
        let state = app.staticTexts["player-state"]
        let done = XCTNSPredicateExpectation(predicate: NSPredicate(format: "label == %@", text), object: state)
        let result = XCTWaiter.wait(for: [done], timeout: 30)
        XCTAssertEqual(result, .completed, "播放状态是「\(state.exists ? state.label : "无")」，应为「\(text)」")
    }

    private func capture(_ name: String) {
        let shot = XCTAttachment(screenshot: XCUIScreen.main.screenshot())
        shot.name = name
        shot.lifetime = .keepAlways
        add(shot)
    }
}
