import { ReactNode } from 'react'
import { NavLink } from 'react-router-dom'
import { useTranslation } from 'react-i18next'
import { Icon } from '@/components/ui/icon'
import { useCurrentRole } from '@/lib/useCurrentRole'
import { useBuilderStatus } from '@/lib/api'
import { hasPlatformPermission } from '@/lib/permissions'
import { Tooltip, TooltipTrigger, TooltipContent, TooltipProvider } from '@/components/ui/tooltip'
import { Separator } from '@/components/ui/separator'
import { NAV_SECTIONS, NavItemDef } from './nav'
import { ModeSwitch } from './ModeSwitch'
import orbitWordmark from '@/assets/images/logo/orbit-transparent.png'

function label(key: string, t: (k: string) => string): string {
  return key.includes('.') ? t(key) : key
}

export function NavRow({
  item,
  onNavigate,
  alwaysShowLabel = false,
}: {
  item: NavItemDef
  onNavigate?: () => void
  /**
   * MobileNav's "More" sheet is a full-width list (not an icon rail) and
   * must always show labels regardless of viewport width — the `lg:inline`
   * default here is for the Sidebar's own icon-only tablet rail only.
   */
  alwaysShowLabel?: boolean
}) {
  const { t } = useTranslation()
  const itemLabel = label(item.labelKey, t)

  const link = (
    <NavLink
      to={item.path}
      end={item.path === '/apps'}
      onClick={onNavigate}
      // The label span is `hidden` (display:none) on the tablet icon rail and the
      // icon is aria-hidden, so without this the link has no accessible name there.
      aria-label={itemLabel}
      // Active tint/color/weight is expressed as static Tailwind
      // classes keyed off `aria-current`, not NavLink's `style`
      // function prop: Radix's Tooltip.Trigger asChild clones this
      // element and merges its own props via a naive object-spread
      // for `style`, which silently collapses a *function* style prop
      // into `{}` (spreading a function has no enumerable own
      // properties) -- the active tint/weight/color never applied.
      // aria-current itself is unaffected (NavLink sets it directly,
      // not through the props Radix merges), so keying off it in CSS
      // sidesteps the bug entirely.
      className="group relative flex items-center gap-2.5 rounded-[8px] px-3 py-2 text-sm text-[var(--text-secondary)] no-underline transition-colors aria-[current=page]:bg-[var(--primary-tint)] aria-[current=page]:text-[var(--text-primary)] aria-[current=page]:font-semibold"
    >
      {({ isActive }) => (
        <>
          {isActive && (
            <span
              className="absolute left-0 top-1/2 h-4 w-0.5 -translate-y-1/2 rounded-full"
              style={{ background: 'var(--primary)' }}
            />
          )}
          <Icon name={item.icon} size={18} fill={isActive ? 1 : 0} />
          <span className={alwaysShowLabel ? 'inline' : 'hidden lg:inline'}>{itemLabel}</span>
        </>
      )}
    </NavLink>
  )

  // MobileNav's "More" sheet always renders the label inline (alwaysShowLabel),
  // so a hover tooltip there would just repeat visible text -- only the
  // Sidebar's icon-only tablet rail needs it. And even on Sidebar, the label
  // itself becomes visible again at `lg` (desktop), so the tooltip content is
  // forced hidden there too instead of duplicating it on hover.
  if (alwaysShowLabel) return link

  return (
    // Self-contained provider: NavRow is reused by MobileNav.tsx's "More"
    // sheet too, which has no TooltipProvider ancestor of its own — Radix's
    // Tooltip.Trigger requires one to be mounted, or the trigger silently
    // fails to render as an anchor.
    <TooltipProvider delayDuration={200}>
      <Tooltip>
        <TooltipTrigger asChild>{link}</TooltipTrigger>
        <TooltipContent side="right" className="lg:hidden">
          {itemLabel}
        </TooltipContent>
      </Tooltip>
    </TooltipProvider>
  )
}

interface SidebarProps {
  companyName: string
  banner?: ReactNode
  footer: ReactNode
}

/** Sidebar desktop — logo, nav role-aware (omite via RoleGate), banner, footer. */
export function Sidebar({ companyName, banner, footer }: SidebarProps) {
  const { t } = useTranslation()
  const role = useCurrentRole()
  // The simple interface needs the AI builder: without it the switch would lead nowhere (HCH-20).
  const builderAvailable = useBuilderStatus().data?.available === true

  // SPEC_DEVIATION: design.md didn't cover the logo/company-name block's
  // fate at 72px tablet width. A horizontal wordmark + company name can't
  // fit an icon-only rail, so both are hidden below `lg` (desktop) rather
  // than introducing a new icon-only logo asset not requested in scope.
  return (
    // Layout: logo, company name, banner, mode switch and footer are fixed (shrink-0); only the nav
    // scrolls, with a soft scrollbar. Flex children shrink by default, so on a short window the
    // company name collapsed to zero height, the footer ran past the window and the menu never
    // scrolled. If even the fixed parts do not fit (a very short window) the whole sidebar scrolls.
    <aside className="soft-scroll sticky top-0 h-screen flex-col overflow-y-auto border-r border-[var(--border)] bg-[var(--surface)] px-3.5 py-5 hidden md:flex md:w-[72px] lg:w-[264px]">
      <div className="mb-4 hidden shrink-0 items-center gap-2.5 px-2 lg:flex">
        <div className="flex items-start min-w-0 flex-col">
          <img src={orbitWordmark} alt="Orbit" className="mb-0.5 h-[20px] w-auto object-contain" />
          <span className="text-[12px] text-[var(--text-tertiary)]">{t('app.subtitle')}</span>
        </div>
      </div>

      <div className="mb-4 hidden shrink-0 truncate px-2 text-[13px] font-semibold text-[var(--text-secondary)] lg:block">
        {companyName}
      </div>
      <div className="mb-4 shrink-0 border-t border-[var(--border)]" />

      {/* -mx-1/px-1 leave room for the focus ring of a link at the scroller's edge, which overflow would clip. */}
      <nav className="soft-scroll -mx-1 flex min-h-[112px] flex-1 flex-col gap-4 overflow-y-auto px-1">
        {NAV_SECTIONS.map((section) => ({
          section,
          visible: section.items.filter(
            (item) => !item.platformAction || hasPlatformPermission(role, item.platformAction),
          ),
        }))
          .filter(({ visible }) => visible.length > 0)
          // Separator goes between *rendered* sections, not raw NAV_SECTIONS
          // position -- if a role ever fully gates out the first section(s),
          // the separator must not lead the remaining ones.
          .map(({ section, visible }, index) => (
            <div key={section.titleKey} className="flex flex-col gap-0.5">
              {index > 0 && (
                <Separator decorative={false} className="mb-1.5 md:block lg:hidden" />
              )}
              <span className="mb-1 hidden px-3 text-[12px] font-semibold uppercase tracking-wider text-[var(--text-tertiary)] lg:block">
                {t(section.titleKey)}
              </span>
              {visible.map((item) => (
                <NavRow key={item.path} item={item} />
              ))}
            </div>
          ))}
      </nav>

      {banner && <div className="shrink-0">{banner}</div>}

      {/* The label hides on the 72px tablet rail like the other sidebar labels; the switch keeps its aria-label. */}
      {builderAvailable && (
        <ModeSwitch advanced className="mb-3 shrink-0 px-2 md:justify-center lg:justify-start" labelClassName="hidden lg:inline" />
      )}

      <div className="shrink-0">{footer}</div>
    </aside>
  )
}
