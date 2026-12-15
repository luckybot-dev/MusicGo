import { Check, ExternalLink, Settings2, SlidersHorizontal } from 'lucide-react'
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import {
  DEFAULT_SEARCH_SOURCES,
  buildSearchUrlForSource,
  sanitizeHttpUrl,
} from '../lib/externalLinks'
import type { ExternalSearchSource, Track } from '../types/api'
import { OriginalLinkIcon, SearchSourceIcon } from './PlatformIcons'

interface ExternalMusicMenuProps {
  track: Pick<Track, 'source' | 'source_id' | 'title' | 'artist' | 'url'>
  cleanQuery?: string
  sources?: ExternalSearchSource[]
  preferredSourceId?: string
  onChangePreferred: (sourceId: string) => void
  onManageSources?: () => void
  variant?: 'dock' | 'compact'
}

interface PopoverPos {
  top: number
  left: number
  placement: 'bottom' | 'top'
}

export function ExternalMusicMenu({
  track,
  cleanQuery,
  sources = DEFAULT_SEARCH_SOURCES,
  preferredSourceId = 'spotify',
  onChangePreferred,
  onManageSources,
  variant = 'compact',
}: ExternalMusicMenuProps) {
  const [open, setOpen] = useState(false)
  const [pos, setPos] = useState<PopoverPos>({ top: 0, left: 0, placement: 'bottom' })
  const rootRef = useRef<HTMLDivElement>(null)
  const triggerRef = useRef<HTMLButtonElement>(null)
  const popoverRef = useRef<HTMLDivElement>(null)

  const effectiveSources = sources.length > 0 ? sources : DEFAULT_SEARCH_SOURCES
  const activeSource =
    effectiveSources.find((s) => s.id === preferredSourceId) ?? effectiveSources[0]
  const safeOriginalUrl = sanitizeHttpUrl(track.url)

  const updatePosition = useCallback(() => {
    const trigger = triggerRef.current
    if (!trigger) return
    const rect = trigger.getBoundingClientRect()
    const popoverEl = popoverRef.current
    const popWidth = popoverEl ? popoverEl.offsetWidth : variant === 'dock' ? 196 : 244
    const popHeight = popoverEl ? popoverEl.offsetHeight : variant === 'dock' ? 250 : 120
    const margin = 8
    const gap = 6

    const spaceBelow = window.innerHeight - rect.bottom - margin
    const spaceAbove = rect.top - margin
    const placement: 'bottom' | 'top' =
      spaceBelow >= popHeight || spaceBelow >= spaceAbove ? 'bottom' : 'top'

    const top =
      placement === 'bottom'
        ? Math.min(window.innerHeight - margin - popHeight, rect.bottom + gap)
        : Math.max(margin, rect.top - gap - popHeight)

    const idealLeft = rect.right - popWidth
    const left = Math.max(margin, Math.min(idealLeft, window.innerWidth - margin - popWidth))

    setPos({ top, left, placement })
  }, [variant])

  useLayoutEffect(() => {
    if (!open) return
    updatePosition()
    const raf = window.requestAnimationFrame(updatePosition)
    return () => window.cancelAnimationFrame(raf)
  }, [open, updatePosition, effectiveSources.length])

  useEffect(() => {
    if (!open) return
    function onPointerDown(e: MouseEvent) {
      const target = e.target as Node
      if (rootRef.current?.contains(target)) return
      if (popoverRef.current?.contains(target)) return
      setOpen(false)
    }
    function onKeyDown(e: KeyboardEvent) {
      if (e.key === 'Escape') setOpen(false)
    }
    function onViewportChange() {
      updatePosition()
    }
    document.addEventListener('mousedown', onPointerDown)
    document.addEventListener('keydown', onKeyDown)
    window.addEventListener('resize', onViewportChange)
    window.addEventListener('scroll', onViewportChange, true)
    return () => {
      document.removeEventListener('mousedown', onPointerDown)
      document.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('resize', onViewportChange)
      window.removeEventListener('scroll', onViewportChange, true)
    }
  }, [open, updatePosition])

  if (variant === 'dock') {
    return (
      <div className="ext-dock" ref={rootRef} aria-label="外部搜歌入口">
        {effectiveSources.map((src) => {
          const href = buildSearchUrlForSource(src, cleanQuery, track)
          if (!href) return null
          const isDefault = src.id === activeSource.id
          return (
            <a
              key={src.id}
              href={href}
              target="_blank"
              rel="noopener noreferrer"
              className={`ext-dock-link ${isDefault ? 'ext-dock-link--active' : ''}`}
              title={`在 ${src.name} 中查找${isDefault ? '（当前默认）' : ''}`}
              aria-label={`在 ${src.name} 中查找`}
            >
              <SearchSourceIcon source={src} size={16} />
            </a>
          )
        })}

        {safeOriginalUrl ? (
          <a
            href={safeOriginalUrl}
            target="_blank"
            rel="noopener noreferrer"
            className="ext-dock-link"
            title="打开原链接"
            aria-label="打开原链接"
          >
            <OriginalLinkIcon size={15} />
          </a>
        ) : null}

        <span className="ext-dock-divider" aria-hidden="true" />

        <button
          ref={triggerRef}
          type="button"
          className={`ext-dock-config-btn ${open ? 'ext-dock-config-btn--open' : ''}`}
          aria-expanded={open}
          aria-haspopup="menu"
          title={`切换默认搜索来源（当前：${activeSource.name}）`}
          aria-label={`切换默认搜索来源（当前：${activeSource.name}）`}
          onClick={() => setOpen((prev) => !prev)}
        >
          <SlidersHorizontal size={14} />
        </button>

        {open
          ? createPortal(
              <div
                ref={popoverRef}
                className={`ext-default-popover ext-popover--${pos.placement}`}
                role="menu"
                aria-label="选择默认搜索来源"
                style={{ position: 'fixed', top: `${pos.top}px`, left: `${pos.left}px` }}
              >
                <div className="ext-popover-heading">默认搜索来源</div>
                {effectiveSources.map((src) => {
                  const selected = src.id === activeSource.id
                  return (
                    <button
                      key={src.id}
                      type="button"
                      role="menuitemradio"
                      aria-checked={selected}
                      className={`ext-popover-item ${selected ? 'ext-popover-item--active' : ''}`}
                      onClick={() => {
                        onChangePreferred(src.id)
                        setOpen(false)
                      }}
                    >
                      <span className="ext-popover-item-left">
                        <SearchSourceIcon source={src} size={15} />
                        <span>{src.name}</span>
                      </span>
                      {selected ? <Check size={14} className="ext-default-check" /> : null}
                    </button>
                  )
                })}
                {onManageSources ? (
                  <>
                    <div className="ext-popover-sep" />
                    <button
                      type="button"
                      role="menuitem"
                      className="ext-popover-item ext-manage-btn"
                      onClick={() => {
                        setOpen(false)
                        onManageSources()
                      }}
                    >
                      <span className="ext-popover-item-left">
                        <Settings2 size={14} />
                        <span>管理搜索来源…</span>
                      </span>
                    </button>
                  </>
                ) : null}
              </div>,
              document.body,
            )
          : null}
      </div>
    )
  }

  return (
    <div className="ext-menu" ref={rootRef}>
      <button
        ref={triggerRef}
        type="button"
        className="icon-btn ext-compact-trigger"
        aria-expanded={open}
        aria-haspopup="dialog"
        title={`去外部查找（当前默认：${activeSource.name}）`}
        aria-label={`去外部查找（当前默认：${activeSource.name}）`}
        onClick={() => setOpen((prev) => !prev)}
      >
        <ExternalLink size={15} />
      </button>

      {open
        ? createPortal(
            <div
              ref={popoverRef}
              className={`ext-compact-popover ext-popover--${pos.placement}`}
              role="dialog"
              aria-label="外部搜歌平台"
              style={{ position: 'fixed', top: `${pos.top}px`, left: `${pos.left}px` }}
            >
              <div className="ext-popover-section">
                <div className="ext-popover-heading">去外部搜歌</div>
                <div className="ext-popover-icons">
                  {effectiveSources.map((src) => {
                    const href = buildSearchUrlForSource(src, cleanQuery, track)
                    if (!href) return null
                    const isDefault = src.id === activeSource.id
                    return (
                      <a
                        key={src.id}
                        href={href}
                        target="_blank"
                        rel="noopener noreferrer"
                        className={`ext-icon-link ${isDefault ? 'ext-icon-link--active' : ''}`}
                        title={`在 ${src.name} 中查找`}
                        aria-label={`在 ${src.name} 中查找`}
                        onClick={() => setOpen(false)}
                      >
                        <SearchSourceIcon source={src} size={15} />
                      </a>
                    )
                  })}
                  {safeOriginalUrl ? (
                    <a
                      href={safeOriginalUrl}
                      target="_blank"
                      rel="noopener noreferrer"
                      className="ext-icon-link"
                      title="打开原链接"
                      aria-label="打开原链接"
                      onClick={() => setOpen(false)}
                    >
                      <OriginalLinkIcon size={14} />
                    </a>
                  ) : null}
                </div>
              </div>

              <div className="ext-popover-sep" />

              <div className="ext-popover-section">
                <div className="ext-popover-heading-row">
                  <span className="ext-popover-heading">默认源</span>
                  {onManageSources ? (
                    <button
                      type="button"
                      className="ext-popover-manage-link"
                      onClick={() => {
                        setOpen(false)
                        onManageSources()
                      }}
                    >
                      管理
                    </button>
                  ) : null}
                </div>
                <div className="ext-popover-icons">
                  {effectiveSources.map((src) => {
                    const selected = src.id === activeSource.id
                    return (
                      <button
                        key={src.id}
                        type="button"
                        aria-pressed={selected}
                        className={`ext-default-chip ${selected ? 'ext-default-chip--active' : ''}`}
                        title={`设 ${src.name} 为默认`}
                        aria-label={`设 ${src.name} 为默认`}
                        onClick={() => onChangePreferred(src.id)}
                      >
                        <SearchSourceIcon source={src} size={14} />
                      </button>
                    )
                  })}
                </div>
              </div>
            </div>,
            document.body,
          )
        : null}
    </div>
  )
}
