import { useState, type FormEvent } from 'react'
import { ArrowRight } from 'lucide-react'
import { parseCredentialsFromInput } from '../lib/credentials'

interface EntryPromptProps {
  initialRoomId?: string
  errorMessage?: string | null
  onSubmitCredentials: (params: { roomId?: string; token?: string; inviteCode?: string }) => void
}

export function EntryPrompt({ initialRoomId, errorMessage, onSubmitCredentials }: EntryPromptProps) {
  const [rawInput, setRawInput] = useState('')
  const [localError, setLocalError] = useState<string | null>(null)

  const handleSubmit = (e: FormEvent) => {
    e.preventDefault()
    const parsed = parseCredentialsFromInput(rawInput)
    const roomId = parsed.roomId ?? initialRoomId
    if (!parsed.token) {
      setLocalError('未在链接中检测到访问令牌（需包含 #token=mgt_... 或直接粘贴令牌）')
      return
    }
    setLocalError(null)
    onSubmitCredentials({
      roomId,
      token: parsed.token,
      inviteCode: parsed.inviteCode,
    })
  }

  const shownError = localError ?? errorMessage

  return (
    <main className="entry-shell">
      <div className="entry-box">
        <h1 className="entry-title">MusicGo</h1>
        <p className="entry-desc">
          粘贴包含房间号与访问令牌的链接（例如 /rooms/r_...#token=mgt_...），读取后将自动清除地址栏凭据并只保存在本机。
        </p>
        <form className="field-row entry-form" onSubmit={handleSubmit}>
          <input
            className="text-input"
            type="text"
            enterKeyHint="go"
            value={rawInput}
            onChange={(e) => setRawInput(e.target.value)}
            placeholder="粘贴房间链接或访问令牌"
            aria-label="房间链接或访问令牌"
            autoFocus
          />
          <button className="primary-btn" type="submit">
            <span>进入房间</span>
            <ArrowRight size={16} />
          </button>
        </form>
        {shownError && (
          <div className="inline-notice" role="alert">
            <strong>无法进入</strong>
            <span>{shownError}</span>
          </div>
        )}
      </div>
    </main>
  )
}
