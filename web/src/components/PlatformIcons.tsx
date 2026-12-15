import { ExternalLink, Globe } from 'lucide-react'
import type { BuiltinSearchSourceId, ExternalMusicPlatform, ExternalSearchSource } from '../types/api'

interface IconProps {
  size?: number
  className?: string
}

// Upstream monochrome brand SVG from simple-icons (simple-icons:spotify)
export function SpotifyIcon({ size = 16, className }: IconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <path
        fill="currentColor"
        d="M12 0C5.4 0 0 5.4 0 12s5.4 12 12 12s12-5.4 12-12S18.66 0 12 0m5.521 17.34c-.24.359-.66.48-1.021.24c-2.82-1.74-6.36-2.101-10.561-1.141c-.418.122-.779-.179-.899-.539c-.12-.421.18-.78.54-.9c4.56-1.021 8.52-.6 11.64 1.32c.42.18.479.659.301 1.02m1.44-3.3c-.301.42-.841.6-1.262.3c-3.239-1.98-8.159-2.58-11.939-1.38c-.479.12-1.02-.12-1.14-.6s.12-1.021.6-1.141C9.6 9.9 15 10.561 18.72 12.84c.361.181.54.78.241 1.2m.12-3.36C15.24 8.4 8.82 8.16 5.16 9.301c-.6.179-1.2-.181-1.38-.721c-.18-.601.18-1.2.72-1.381c4.26-1.26 11.28-1.02 15.721 1.621c.539.3.719 1.02.419 1.56c-.299.421-1.02.599-1.559.3"
      />
    </svg>
  )
}

// Upstream monochrome brand SVG from simple-icons (simple-icons:applemusic)
export function AppleMusicIcon({ size = 16, className }: IconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <path
        fill="currentColor"
        d="M23.994 6.124a9.2 9.2 0 0 0-.24-2.19c-.317-1.31-1.062-2.31-2.18-3.043a5 5 0 0 0-1.877-.726a10.5 10.5 0 0 0-1.564-.15c-.04-.003-.083-.01-.124-.013H5.986q-.227.014-.455.026c-.747.043-1.49.123-2.193.4c-1.336.53-2.3 1.452-2.865 2.78c-.192.448-.292.925-.363 1.408a11 11 0 0 0-.1 1.18c0 .032-.007.062-.01.093v12.223l.027.424c.05.815.154 1.624.497 2.373c.65 1.42 1.738 2.353 3.234 2.801c.42.127.856.187 1.293.228c.555.053 1.11.06 1.667.06h11.03a13 13 0 0 0 1.57-.1c.822-.106 1.596-.35 2.295-.81a5.05 5.05 0 0 0 1.88-2.207c.186-.42.293-.87.37-1.324c.113-.675.138-1.358.137-2.04c-.002-3.8 0-7.595-.003-11.393zm-6.423 3.99v5.712c0 .417-.058.827-.244 1.206c-.29.59-.76.962-1.388 1.14q-.524.15-1.07.173c-.95.045-1.773-.6-1.943-1.536a1.88 1.88 0 0 1 1.038-2.022c.323-.16.67-.25 1.018-.324c.378-.082.758-.153 1.134-.24c.274-.063.457-.23.51-.516a1 1 0 0 0 .02-.193q0-2.723-.002-5.443a.7.7 0 0 0-.026-.185c-.04-.15-.15-.243-.304-.234c-.16.01-.318.035-.475.066q-1.14.226-2.28.456l-2.325.47l-1.374.278l-.048.013c-.277.077-.377.203-.39.49q-.002.063 0 .13c-.002 2.602 0 5.204-.003 7.805c0 .42-.047.836-.215 1.227c-.278.64-.77 1.04-1.434 1.233q-.526.152-1.075.172c-.96.036-1.755-.6-1.92-1.544c-.14-.812.23-1.685 1.154-2.075c.357-.15.73-.232 1.108-.31c.287-.06.575-.116.86-.177q.574-.126.6-.714v-.15l.002-8.882c0-.123.013-.25.042-.37c.07-.285.273-.448.546-.518c.255-.066.515-.112.774-.165q1.1-.224 2.2-.444l2.27-.46l2.01-.403c.22-.043.442-.088.663-.106c.31-.025.523.17.554.482q.012.11.012.223q.003 2.866 0 5.732z"
      />
    </svg>
  )
}

// Upstream monochrome brand SVG from simple-icons (simple-icons:youtubemusic)
export function YouTubeMusicIcon({ size = 16, className }: IconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <path
        fill="currentColor"
        d="M12 0C5.376 0 0 5.376 0 12s5.376 12 12 12s12-5.376 12-12S18.624 0 12 0m0 19.104c-3.924 0-7.104-3.18-7.104-7.104S8.076 4.896 12 4.896s7.104 3.18 7.104 7.104s-3.18 7.104-7.104 7.104m0-13.332c-3.432 0-6.228 2.796-6.228 6.228S8.568 18.228 12 18.228s6.228-2.796 6.228-6.228S15.432 5.772 12 5.772M9.684 15.54V8.46L15.816 12z"
      />
    </svg>
  )
}

// Upstream monochrome brand SVG from simple-icons (simple-icons:neteasecloudmusic / Iconfont Logo_NetEaseCloudMusic)
export function NetEaseIcon({ size = 16, className }: IconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <path
        fill="currentColor"
        d="M13.046 9.388a4 4 0 0 0-.66.19c-.809.312-1.447.991-1.666 1.775a2.3 2.3 0 0 0-.074.81a1.85 1.85 0 0 0 .764 1.35a1.483 1.483 0 0 0 2.01-.286c.406-.531.355-1.183.24-1.636c-.098-.387-.22-.816-.345-1.249a65 65 0 0 1-.269-.954m-.82 10.07c-3.984 0-7.224-3.24-7.224-7.223c0-.98.226-3.02 1.884-4.822A7.2 7.2 0 0 1 9.502 5.6a.792.792 0 1 1 .587 1.472a5.62 5.62 0 0 0-2.795 2.462a5.54 5.54 0 0 0-.707 2.7a5.645 5.645 0 0 0 5.638 5.638c1.844 0 3.627-.953 4.542-2.428c1.042-1.68.772-3.931-.627-5.238a3.3 3.3 0 0 0-1.437-.777c.172.589.334 1.18.494 1.772c.284 1.12.1 2.181-.519 2.989c-.39.51-.956.888-1.592 1.064a3.04 3.04 0 0 1-2.58-.44a3.45 3.45 0 0 1-1.44-2.514c-.04-.467.002-.93.128-1.376c.35-1.256 1.356-2.339 2.622-2.826a5.5 5.5 0 0 1 .823-.246l-.134-.505c-.37-1.371.25-2.579 1.547-3.007a2.4 2.4 0 0 1 1.025-.105c.792.09 1.476.592 1.709 1.023c.258.507-.096 1.153-.706 1.153a.8.8 0 0 1-.54-.213c-.088-.08-.163-.174-.259-.247a.83.83 0 0 0-.632-.166a.81.81 0 0 0-.634.551c-.056.191-.031.406.02.595c.07.256.159.597.217.82c1.11.098 2.162.54 2.97 1.296c1.974 1.844 2.35 4.886.892 7.233c-1.197 1.93-3.509 3.177-5.889 3.177zM0 12c0 6.627 5.373 12 12 12s12-5.373 12-12S18.627 0 12 0S0 5.373 0 12"
      />
    </svg>
  )
}

// Upstream monochrome brand SVG from Alibaba Iconfont (iconfont.cn id=38599607, QQyinle3)
export function QQMusicIcon({ size = 16, className }: IconProps) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="102.4 102.3 768 768.1"
      fill="none"
      className={className}
      aria-hidden="true"
    >
      <path
        fill="currentColor"
        d="M629.9648 137.3184c-35.328 10.1888-70.4 21.9136-106.24 30.3104-40.448 9.472-82.0224 14.0288-123.5968 13.5168a226.7136 226.7136 0 0 0-37.12 2.048 21.504 21.504 0 0 0-19.0464 23.1424 21.3504 21.3504 0 0 0 3.6864 10.24c19.456 34.7136 39.68 68.608 59.648 102.0416 16.896 29.5424 33.28 59.392 51.2 88.9856 21.248 36.7104 43.264 72.9088 64.7168 109.6192 3.584 5.888 6.144 11.9808 10.24 20.1728-12.288-1.28-21.504-2.304-30.9248-2.816a181.8624 181.8624 0 0 0-79.36 12.7488 168.5504 168.5504 0 0 0-98.304 93.5936c-9.5232 23.3472-11.776 48.9984-6.4 73.6768a144.64 144.64 0 0 0 96.512 106.5472c12.4928 6.7072 26.112 11.008 40.192 12.8 25.088 2.6624 50.4832 1.536 75.264-3.328 17.5104-4.4032 34.6624-10.24 51.2-17.6128a160.256 160.256 0 0 0 68.8128-63.744 127.0784 127.0784 0 0 0 3.072-124.16c-11.52-22.2208-25.6-43.3664-37.632-64.768-16.384-28.5696-32.768-57.1392-49.408-85.7088-21.504-37.2224-43.264-74.1888-64.7168-111.104a336.0256 336.0256 0 0 1-13.056-25.5488 467.5584 467.5584 0 0 0 210.1248-229.4784l2.816 1.792c3.072 17.8176 6.656 35.4304 8.704 53.5552a20.8384 20.8384 0 0 0 9.216 17.3056 378.0608 378.0608 0 0 1 140.288 211.1488c9.728 41.0624 12.8 83.456 8.96 125.44a349.8496 349.8496 0 0 1-19.456 94.6176 460.8 460.8 0 0 1-33.792 71.8848 372.224 372.224 0 0 1-97.536 109.1584 399.7184 399.7184 0 0 1-81.92 46.6432 385.3824 385.3824 0 0 1-98.048 27.0336 395.3152 395.3152 0 0 1-102.4 0 360.96 360.96 0 0 1-122.5728-37.7344 392.6528 392.6528 0 0 1-174.08-178.4832 327.0144 327.0144 0 0 1-30.208-96.6656A485.2736 485.2736 0 0 1 102.4 484.864a386.7136 386.7136 0 0 1 95.232-250.368A362.5984 362.5984 0 0 1 321.536 140.8c22.5792-10.0352 45.8752-18.5344 69.632-25.4976a351.232 351.232 0 0 1 134.4-10.7008 476.672 476.672 0 0 1 67.2768 13.5168c9.728 2.4576 19.3536 5.5296 28.672 9.216 2.9184 1.4336 5.7344 3.072 8.448 4.8128v5.12z"
      />
    </svg>
  )
}

export function OriginalLinkIcon({ size = 16, className }: IconProps) {
  return <ExternalLink size={size} className={className} aria-hidden="true" />
}

function getSourceMonogram(name: string): string | null {
  const trimmed = name.trim()
  if (!trimmed) return null
  const match = trimmed.match(/[\p{L}\p{N}]/u)
  if (!match) return null
  return match[0].toUpperCase()
}

export function CustomSourceIcon({
  name,
  size = 16,
  className,
}: IconProps & { name: string }) {
  const glyph = getSourceMonogram(name)
  if (!glyph) {
    return <Globe size={size} className={className} aria-hidden="true" />
  }
  return (
    <span
      className={`custom-source-badge ${className ?? ''}`.trim()}
      style={{ width: size, height: size, fontSize: Math.max(9, Math.round(size * 0.62)) }}
      aria-hidden="true"
    >
      {glyph}
    </span>
  )
}

export function PlatformIcon({
  platform,
  size = 16,
  className,
}: IconProps & { platform: BuiltinSearchSourceId | ExternalMusicPlatform }) {
  switch (platform) {
    case 'spotify':
      return <SpotifyIcon size={size} className={className} />
    case 'apple_music':
      return <AppleMusicIcon size={size} className={className} />
    case 'youtube_music':
      return <YouTubeMusicIcon size={size} className={className} />
    case 'netease':
      return <NetEaseIcon size={size} className={className} />
    case 'qqmusic':
      return <QQMusicIcon size={size} className={className} />
    case 'original':
      return <OriginalLinkIcon size={size} className={className} />
  }
}

export function SearchSourceIcon({
  source,
  size = 16,
  className,
}: IconProps & { source: Pick<ExternalSearchSource, 'id' | 'name' | 'icon'> }) {
  const iconKind = source.icon && source.icon !== 'custom' ? source.icon : null
  if (
    iconKind === 'spotify' ||
    iconKind === 'apple_music' ||
    iconKind === 'youtube_music' ||
    iconKind === 'netease' ||
    iconKind === 'qqmusic'
  ) {
    return <PlatformIcon platform={iconKind} size={size} className={className} />
  }
  return <CustomSourceIcon name={source.name} size={size} className={className} />
}
