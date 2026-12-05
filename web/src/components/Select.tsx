import React, { useEffect, useId, useLayoutEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import { Check, ChevronDown, Search } from 'lucide-react'
import { useI18n } from '../contexts/I18nContext'

interface Option {
  value: string
  label: string
  description?: string
  disabled: boolean
}

function optionText(node: React.ReactNode): string {
  if (typeof node === 'string' || typeof node === 'number') return String(node)
  if (Array.isArray(node)) return node.map(optionText).join('')
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) return optionText(node.props.children)
  return ''
}

// 复用现有 option 声明和 value 事件接口，选项通过自定义面板渲染。
function parseOptions(children: React.ReactNode): Option[] {
  return React.Children.toArray(children).flatMap((child) => {
    if (!React.isValidElement<React.OptionHTMLAttributes<HTMLOptionElement> & { 'data-description'?: string }>(child)) return []
    if (child.type === React.Fragment) return parseOptions(child.props.children)
    if (child.type !== 'option') return []
    const label = optionText(child.props.children)
    return [{ value: String(child.props.value ?? label), label, description: child.props['data-description'], disabled: Boolean(child.props.disabled) }]
  })
}

type SelectProps = Pick<React.SelectHTMLAttributes<HTMLSelectElement>, 'id' | 'value' | 'onChange' | 'disabled' | 'children' | 'className' | 'name' | 'aria-label'> & {
  searchable?: boolean
  searchPlaceholder?: string
}

export function Select({ id, value, onChange, disabled = false, children, className = '', searchable, searchPlaceholder, name, 'aria-label': ariaLabel }: SelectProps) {
  const { t } = useI18n()
  const autoId = useId()
  const listId = `${id || autoId}-options`
  const options = useMemo(() => parseOptions(children), [children])
  const selected = options.find((option) => option.value === String(value ?? ''))
  const [open, setOpen] = useState(false)
  const [query, setQuery] = useState('')
  const [active, setActive] = useState(0)
  const [position, setPosition] = useState<React.CSSProperties>({ visibility: 'hidden' })
  const trigger = useRef<HTMLButtonElement>(null)
  const panel = useRef<HTMLDivElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const search = useRef<HTMLInputElement>(null)
  const typeahead = useRef({ text: '', at: 0 })
  const showSearch = searchable ?? options.length >= 10
  const filtered = useMemo(() => {
    const term = query.trim().toLowerCase()
    return options.filter((option) => !term || `${option.label} ${option.value} ${option.description || ''}`.toLowerCase().includes(term))
  }, [options, query])

  const close = (restoreFocus = false) => {
    setOpen(false)
    if (restoreFocus) trigger.current?.focus({ preventScroll: true })
  }
  const show = () => {
    if (disabled) return
    setQuery('')
    setActive(Math.max(0, options.findIndex((option) => option.value === String(value ?? '') && !option.disabled)))
    setOpen(true)
  }
  const choose = (option: Option) => {
    if (option.disabled) return
    if (option.value !== String(value ?? '')) {
      const target = { value: option.value, name: name || '', id: id || '' }
      onChange?.({ target, currentTarget: target } as React.ChangeEvent<HTMLSelectElement>)
    }
    close(true)
  }

  useEffect(() => {
    if (disabled) setOpen(false)
  }, [disabled])

  useLayoutEffect(() => {
    if (!open) return
    // 面板挂到 body，避免被表格、抽屉或弹窗的 overflow 裁切。
    const place = () => {
      const rect = trigger.current?.getBoundingClientRect()
      if (!rect) return
      if (rect.bottom < 0 || rect.top > window.innerHeight) {
        close()
        return
      }
      const below = window.innerHeight - rect.bottom - 12
      const above = rect.top - 12
      const height = Math.min(320, (showSearch ? 52 : 12) + options.length * 36)
      const upwards = below < height && above > below
      const width = Math.min(Math.max(rect.width, 180), window.innerWidth - 24)
      setPosition({
        position: 'fixed',
        width,
        left: Math.max(12, Math.min(rect.left, window.innerWidth - width - 12)),
        top: upwards ? undefined : rect.bottom + 6,
        bottom: upwards ? window.innerHeight - rect.top + 6 : undefined,
        maxHeight: Math.min(320, Math.max(80, upwards ? above : below)),
      })
    }
    const outside = (event: Event) => {
      if (!trigger.current?.contains(event.target as Node) && !panel.current?.contains(event.target as Node)) close()
    }
    const escape = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      event.stopPropagation()
      close(true)
    }
    place()
    if (showSearch) search.current?.focus({ preventScroll: true })
    window.addEventListener('resize', place)
    window.addEventListener('scroll', place, true)
    window.addEventListener('keydown', escape, true)
    document.addEventListener('pointerdown', outside, true)
    document.addEventListener('focusin', outside, true)
    return () => {
      window.removeEventListener('resize', place)
      window.removeEventListener('scroll', place, true)
      window.removeEventListener('keydown', escape, true)
      document.removeEventListener('pointerdown', outside, true)
      document.removeEventListener('focusin', outside, true)
    }
  }, [open, showSearch, options.length])

  useEffect(() => {
    const option = list.current?.querySelector<HTMLElement>(`[data-index="${active}"]`)
    if (!open || !option || !list.current) return
    const itemRect = option.getBoundingClientRect()
    const listRect = list.current.getBoundingClientRect()
    if (itemRect.top < listRect.top) list.current.scrollTop -= listRect.top - itemRect.top
    else if (itemRect.bottom > listRect.bottom) list.current.scrollTop += itemRect.bottom - listRect.bottom
  }, [open, active, filtered])

  const handleKeyDown = (event: React.KeyboardEvent) => {
    if (disabled || event.nativeEvent.isComposing) return
    if (event.key === 'ArrowDown' || event.key === 'ArrowUp') {
      event.preventDefault()
      if (!open) return show()
      const step = event.key === 'ArrowDown' ? 1 : -1
      for (let i = 1; i <= filtered.length; i++) {
        const next = (active + step * i + filtered.length) % filtered.length
        if (!filtered[next].disabled) { setActive(next); break }
      }
    } else if (event.key === 'Enter' || (event.key === ' ' && event.target === trigger.current)) {
      event.preventDefault()
      if (!open) show()
      else if (filtered[active]) choose(filtered[active])
    } else if (event.key === 'Tab' && open) {
      // 先回到触发按钮，让浏览器按表单原顺序移动焦点。
      close(true)
    } else if (open && !showSearch && (event.key === 'Home' || event.key === 'End')) {
      event.preventDefault()
      const available = filtered.map((option, index) => ({ option, index })).filter(({ option }) => !option.disabled)
      const next = event.key === 'Home' ? available[0] : available[available.length - 1]
      if (next) setActive(next.index)
    } else if (!showSearch && event.key.length === 1 && !event.ctrlKey && !event.metaKey && !event.altKey) {
      const now = Date.now()
      typeahead.current.text = (now - typeahead.current.at < 700 ? typeahead.current.text : '') + event.key.toLowerCase()
      typeahead.current.at = now
      const next = options.findIndex((option) => !option.disabled && option.label.toLowerCase().startsWith(typeahead.current.text))
      if (next >= 0) { event.preventDefault(); setActive(next); setOpen(true) }
    }
  }

  return (
    <div className={`inline-flex min-w-0 ${className.includes('w-full') ? 'w-full' : ''}`}>
      <button
        ref={trigger}
        id={id}
        type="button"
        role="combobox"
        aria-label={ariaLabel}
        aria-haspopup="listbox"
        aria-expanded={open}
        aria-controls={open ? listId : undefined}
        aria-activedescendant={open && !showSearch && filtered[active] ? `${listId}-${active}` : undefined}
        disabled={disabled}
        onClick={() => open ? close() : show()}
        onKeyDown={handleKeyDown}
        className={`custom-select flex w-full items-center justify-between gap-3 border border-slate-200 bg-white text-left text-xs text-slate-700 shadow-sm transition hover:border-indigo-300 focus-visible:border-indigo-400 focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-indigo-500/20 disabled:cursor-not-allowed disabled:opacity-50 dark:border-slate-700 dark:bg-slate-900 dark:text-slate-200 dark:hover:border-indigo-500 ${open ? 'ring-2 ring-indigo-500/20 border-indigo-400 dark:border-indigo-500' : ''} ${className}`}
      >
        <span className="min-w-0 flex-1 truncate">{selected?.label || String(value ?? '') || t('select.placeholder')}</span>
        {selected?.description && <span className="shrink-0 font-mono text-[11px] text-slate-400 dark:text-slate-500">{selected.description}</span>}
        <ChevronDown aria-hidden="true" className={`h-3.5 w-3.5 shrink-0 text-slate-400 transition-transform ${open ? 'rotate-180 text-indigo-500' : ''}`} />
      </button>
      {open && createPortal(
        <div ref={panel} style={position} onKeyDown={handleKeyDown} className="custom-select-panel z-[100] flex flex-col overflow-hidden rounded-xl border border-slate-200 bg-white p-1.5 shadow-[0_12px_36px_rgba(15,23,42,0.16)] dark:border-slate-700 dark:bg-slate-900 dark:shadow-[0_12px_36px_rgba(0,0,0,0.5)]">
          {showSearch && (
            <div className="relative mb-1.5 shrink-0">
              <Search aria-hidden="true" className="pointer-events-none absolute left-2.5 top-1/2 h-3.5 w-3.5 -translate-y-1/2 text-slate-400" />
              <input
                ref={search}
                type="search"
                role="combobox"
                aria-label={searchPlaceholder || t('select.search')}
                aria-expanded={true}
                aria-controls={listId}
                aria-autocomplete="list"
                aria-activedescendant={filtered[active] ? `${listId}-${active}` : undefined}
                value={query}
                onChange={(event) => { setQuery(event.target.value); setActive(0) }}
                placeholder={searchPlaceholder || t('select.search')}
                className="w-full rounded-lg border border-slate-200 bg-slate-50 py-2 pl-8 pr-3 text-xs text-slate-900 placeholder:text-slate-400 dark:border-slate-700 dark:bg-slate-950 dark:text-slate-100"
              />
            </div>
          )}
          <div ref={list} id={listId} role="listbox" aria-label={ariaLabel || t('select.options')} className="min-h-0 flex-1 space-y-0.5 overflow-y-auto overscroll-contain">
            {filtered.length === 0 && <div className="px-3 py-6 text-center text-xs text-slate-400">{t('select.empty')}</div>}
            {filtered.map((option, index) => (
              <button
                key={option.value}
                id={`${listId}-${index}`}
                type="button"
                role="option"
                tabIndex={-1}
                data-index={index}
                aria-selected={option.value === String(value ?? '')}
                disabled={option.disabled}
                onMouseEnter={() => !option.disabled && setActive(index)}
                onMouseDown={(event) => event.preventDefault()}
                onClick={() => choose(option)}
                className={`flex w-full items-center justify-between gap-3 rounded-lg px-3 py-2 text-left text-xs leading-5 transition disabled:cursor-not-allowed disabled:opacity-40 ${option.value === String(value ?? '') ? 'bg-indigo-50 font-medium text-indigo-700 dark:bg-indigo-500/20 dark:text-indigo-200' : index === active ? 'bg-slate-100 text-slate-900 dark:bg-slate-800 dark:text-slate-100' : 'text-slate-600 hover:bg-slate-100 dark:text-slate-300 dark:hover:bg-slate-800'}`}
              >
                <span className="min-w-0 flex-1 break-words">{option.label}</span>
                {option.description && <span className="shrink-0 font-mono text-[11px] text-slate-400 dark:text-slate-500">{option.description}</span>}
                <span className="h-3.5 w-3.5 shrink-0">{option.value === String(value ?? '') && <Check aria-hidden="true" className="h-3.5 w-3.5 text-indigo-500" />}</span>
              </button>
            ))}
          </div>
        </div>, document.body,
      )}
    </div>
  )
}
