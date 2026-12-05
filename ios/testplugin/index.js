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
