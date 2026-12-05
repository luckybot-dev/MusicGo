// 只给 iOS 的界面测试用：搜什么都有结果，播放的是 test-server.sh 生成的一段纯音。
export function search({ query }) {
  const tracks = [1, 2, 3].map((n) => ({
    id: `${query}-${n}`,
    name: `${query} ${n}`,
    artists: [{ name: '测试音' }],
    duration: 120000,
  }))
  return { tracks, more: false }
}

export function stream() {
  return { url: 'file://__TONE__', type: 'wav' }
}

// 每 4 秒一行，每行两个词。
export function lyrics() {
  const lines = Array.from({ length: 30 }, (_, i) => {
    const start = i * 4000
    return {
      start,
      end: start + 4000,
      words: [
        { start, end: start + 2000, text: `第 ${i + 1} 行` },
        { start: start + 2000, end: start + 4000, text: '，一起听歌' },
      ],
    }
  })
  return { lines }
}
