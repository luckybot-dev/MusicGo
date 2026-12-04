import { AlertTriangle, ExternalLink, LogIn, RefreshCw, Replace, SkipForward } from 'lucide-react'
import {
  buildYouTubeWatchUrl,
  classifyRecoveryScenario,
  formatCountdownSec,
  getYouTubeRecoveryCopy,
  type YouTubeEnvHints,
  type YouTubeRecoveryState,
} from '../lib/youtubeRecovery'

interface YouTubeRecoveryCardProps {
  recovery: YouTubeRecoveryState
  nowMs: number
  envHints: YouTubeEnvHints
  hasRecentYouTubeSuccess: boolean
  reportBusy: boolean
  onOpenLogin: () => void
  onRetryPlay: () => void
  onJumpToSwitchVersion: () => void
  onReportUnplayable: () => void
}

export function YouTubeEnvNoticeList({
  envHints,
  omitIpWarning = false,
}: {
  envHints: YouTubeEnvHints
  omitIpWarning?: boolean
}) {
  const warnings = omitIpWarning && envHints.isIpAddress
    ? envHints.warnings.filter((w) => !w.includes('IP 地址'))
    : envHints.warnings

  return (
    <div className="yt-env-notes">
      <p className="yt-note-line">{envHints.accountNotice}</p>
      {warnings.map((warning, idx) => (
        <p key={idx} className="yt-note-line yt-note-line--warn">
          {warning}
        </p>
      ))}
    </div>
  )
}

export function YouTubeRecoveryCard({
  recovery,
  nowMs,
  envHints,
  hasRecentYouTubeSuccess,
  reportBusy,
  onOpenLogin,
  onRetryPlay,
  onJumpToSwitchVersion,
  onReportUnplayable,
}: YouTubeRecoveryCardProps) {
  const remainingMs = Math.max(0, recovery.deadlineMs - nowMs)
  const watchUrl = buildYouTubeWatchUrl(recovery.videoId)
  const scenario = classifyRecoveryScenario({
    isIpAddress: envHints.isIpAddress,
    recovery,
    hasRecentYouTubeSuccess,
  })
  const copy = getYouTubeRecoveryCopy({
    scenario,
    hostname: envHints.hostname,
    errorCode: recovery.errorCode,
    reportedUnplayable: recovery.reportedUnplayable,
    hasAttemptedLogin: recovery.hasAttemptedLogin,
  })

  return (
    <section
      className="yt-recovery-card"
      role="region"
      aria-label="YouTube 拒播恢复面板"
      data-testid="youtube-recovery-panel"
      data-recovery-scenario={scenario}
    >
      <div className="yt-recovery-head">
        <span className="yt-recovery-title">
          <AlertTriangle size={15} />
          <span>{copy.title}</span>
        </span>
        {!recovery.reportedUnplayable && (
          <span className="yt-recovery-timer tnum" role="timer" data-testid="youtube-recovery-countdown">
            {recovery.isRetrying
              ? `正在重试加载播放器…（${formatCountdownSec(remainingMs)} 后无人值守上报）`
              : `${formatCountdownSec(remainingMs)} 后无人操作自动投票切歌`}
          </span>
        )}
      </div>

      <p className="yt-recovery-desc">{copy.description}</p>

      <div className="yt-recovery-actions">
        <button
          key={copy.loginAsPrimary ? 'login-primary' : 'login-secondary'}
          type="button"
          className={copy.loginAsPrimary ? 'primary-btn' : 'secondary-btn'}
          data-testid="yt-login-btn"
          onClick={onOpenLogin}
        >
          <LogIn size={14} />
          <span>登录 YouTube</span>
        </button>

        <button
          type="button"
          className="secondary-btn"
          data-testid="yt-retry-btn"
          disabled={recovery.isRetrying}
          onClick={onRetryPlay}
        >
          <RefreshCw size={14} />
          <span>{recovery.isRetrying ? '重试中…' : '重试播放'}</span>
        </button>

        {copy.showSwitchVersion && (
          <button
            type="button"
            className="secondary-btn"
            data-testid="yt-switch-version-btn"
            onClick={onJumpToSwitchVersion}
          >
            <Replace size={14} />
            <span>换个版本</span>
          </button>
        )}

        <a
          className="secondary-btn yt-link-btn"
          data-testid="yt-open-external-btn"
          href={watchUrl}
          target="_blank"
          rel="noopener noreferrer"
        >
          <ExternalLink size={14} />
          <span>在 YouTube 打开</span>
        </a>

        <button
          type="button"
          className="secondary-btn"
          data-testid="yt-vote-unplayable-btn"
          disabled={recovery.reportedUnplayable || reportBusy}
          onClick={onReportUnplayable}
        >
          <SkipForward size={14} />
          <span>{recovery.reportedUnplayable ? '已投无法播放' : '我这里放不了，投票切歌'}</span>
        </button>
      </div>

      <YouTubeEnvNoticeList envHints={envHints} omitIpWarning={scenario === 'ip_origin'} />
    </section>
  )
}
