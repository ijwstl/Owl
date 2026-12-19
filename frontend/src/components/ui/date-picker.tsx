import React, { useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Calendar as CalendarIcon, ChevronLeft, ChevronRight, Clock } from 'lucide-react';
import { cn } from '../../lib/utils';
import { Popover, PopoverContent, PopoverTrigger } from './popover';
import { SimpleSelect } from './select';

function pad2(n: number): string {
  return String(n).padStart(2, '0');
}

function formatYMD(y: number, m: number, d: number): string {
  return `${y}-${pad2(m + 1)}-${pad2(d)}`;
}

function parseYMD(value?: string): { year: number; month: number; day: number } | null {
  if (!value) return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})/.exec(value.trim());
  if (!m) return null;
  const year = Number(m[1]);
  const month = Number(m[2]) - 1;
  const day = Number(m[3]);
  if (month < 0 || month > 11 || day < 1 || day > 31) return null;
  return { year, month, day };
}

function parseDateTimeLocal(
  value?: string
): { year: number; month: number; day: number; hour: number; minute: number } | null {
  if (!value) return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})[T ](\d{2}):(\d{2})/.exec(value.trim());
  if (!m) return null;
  const year = Number(m[1]);
  const month = Number(m[2]) - 1;
  const day = Number(m[3]);
  const hour = Math.min(23, Math.max(0, Number(m[4])));
  const minute = Math.min(59, Math.max(0, Number(m[5])));
  if (month < 0 || month > 11 || day < 1 || day > 31) return null;
  return { year, month, day, hour, minute };
}

interface CalendarGridProps {
  selectedYMD: string;
  onSelectDate: (ymd: string) => void;
  showTodayButton?: boolean;
}

const CalendarGrid: React.FC<CalendarGridProps> = ({
  selectedYMD,
  onSelectDate,
  showTodayButton = true,
}) => {
  const { i18n, t } = useTranslation();
  const isZh = (i18n.language || 'zh-CN').toLowerCase().startsWith('zh');

  const today = useMemo(() => {
    const now = new Date();
    return {
      year: now.getFullYear(),
      month: now.getMonth(),
      day: now.getDate(),
      ymd: formatYMD(now.getFullYear(), now.getMonth(), now.getDate()),
    };
  }, []);

  const parsedSelected = useMemo(() => parseYMD(selectedYMD), [selectedYMD]);
  const [viewYear, setViewYear] = useState<number>(parsedSelected?.year ?? today.year);
  const [viewMonth, setViewMonth] = useState<number>(parsedSelected?.month ?? today.month);

  useEffect(() => {
    if (parsedSelected) {
      setViewYear(parsedSelected.year);
      setViewMonth(parsedSelected.month);
    }
  }, [parsedSelected?.year, parsedSelected?.month]);

  const weekdays = isZh
    ? ['日', '一', '二', '三', '四', '五', '六']
    : ['Su', 'Mo', 'Tu', 'We', 'Th', 'Fr', 'Sa'];

  const monthNamesEn = [
    'Jan',
    'Feb',
    'Mar',
    'Apr',
    'May',
    'Jun',
    'Jul',
    'Aug',
    'Sep',
    'Oct',
    'Nov',
    'Dec',
  ];

  const monthLabel = isZh
    ? `${viewYear}年 ${viewMonth + 1}月`
    : `${monthNamesEn[viewMonth]} ${viewYear}`;

  const cells = useMemo(() => {
    const firstWeekday = new Date(viewYear, viewMonth, 1).getDay();
    const daysInMonth = new Date(viewYear, viewMonth + 1, 0).getDate();
    const prevMonthDays = new Date(viewYear, viewMonth, 0).getDate();

    const list: Array<{ ymd: string; day: number; inMonth: boolean }> = [];
    for (let i = firstWeekday - 1; i >= 0; i--) {
      const d = prevMonthDays - i;
      const dt = new Date(viewYear, viewMonth - 1, d);
      list.push({
        ymd: formatYMD(dt.getFullYear(), dt.getMonth(), dt.getDate()),
        day: d,
        inMonth: false,
      });
    }
    for (let d = 1; d <= daysInMonth; d++) {
      list.push({
        ymd: formatYMD(viewYear, viewMonth, d),
        day: d,
        inMonth: true,
      });
    }
    while (list.length < 42) {
      const nextDay = list.length - (firstWeekday + daysInMonth) + 1;
      const dt = new Date(viewYear, viewMonth + 1, nextDay);
      list.push({
        ymd: formatYMD(dt.getFullYear(), dt.getMonth(), dt.getDate()),
        day: nextDay,
        inMonth: false,
      });
    }
    return list;
  }, [viewYear, viewMonth]);

  const shiftMonth = (delta: number) => {
    const dt = new Date(viewYear, viewMonth + delta, 1);
    setViewYear(dt.getFullYear());
    setViewMonth(dt.getMonth());
  };

  return (
    <div className="space-y-2.5 select-none">
      {/* Month Header */}
      <div className="flex items-center justify-between px-1">
        <button
          type="button"
          onClick={() => shiftMonth(-1)}
          aria-label="Previous month"
          className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-hairline bg-canvas text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
        >
          <ChevronLeft className="h-3.5 w-3.5" />
        </button>
        <span className="text-xs font-semibold text-ink tracking-wide">{monthLabel}</span>
        <button
          type="button"
          onClick={() => shiftMonth(1)}
          aria-label="Next month"
          className="inline-flex h-7 w-7 items-center justify-center rounded-md border border-hairline bg-canvas text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
        >
          <ChevronRight className="h-3.5 w-3.5" />
        </button>
      </div>

      {/* Weekday Labels */}
      <div className="grid grid-cols-7 gap-0.5 text-center">
        {weekdays.map((wd) => (
          <div key={wd} className="py-1 text-[11px] font-medium text-ink-muted">
            {wd}
          </div>
        ))}
      </div>

      {/* Day Grid */}
      <div className="grid grid-cols-7 gap-0.5">
        {cells.map((cell) => {
          const isSelected = cell.ymd === selectedYMD;
          const isToday = cell.ymd === today.ymd;
          return (
            <button
              key={cell.ymd}
              type="button"
              onClick={() => onSelectDate(cell.ymd)}
              className={cn(
                'flex h-8 w-8 items-center justify-center rounded-lg text-xs tabular-nums transition-colors mx-auto',
                isSelected
                  ? 'bg-accent text-accent-fg font-semibold shadow-sm'
                  : isToday
                  ? 'border border-send/60 bg-send/10 text-ink font-semibold hover:bg-send/20'
                  : cell.inMonth
                  ? 'text-ink hover:bg-hover'
                  : 'text-ink-muted/55 hover:bg-hover hover:text-ink-secondary'
              )}
            >
              {cell.day}
            </button>
          );
        })}
      </div>

      {showTodayButton && (
        <div className="flex items-center justify-between border-t border-hairline pt-2 px-0.5">
          <span className="font-mono text-[11px] text-ink-muted">{selectedYMD || today.ymd}</span>
          <button
            type="button"
            onClick={() => {
              setViewYear(today.year);
              setViewMonth(today.month);
              onSelectDate(today.ymd);
            }}
            className="rounded-md px-2 py-1 text-xs font-medium text-send hover:bg-hover transition-colors"
          >
            {t('common.today')}
          </button>
        </div>
      )}
    </div>
  );
};

export interface DatePickerProps {
  value: string; // YYYY-MM-DD
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  className?: string;
}

export const DatePicker: React.FC<DatePickerProps> = ({
  value,
  onChange,
  placeholder,
  disabled,
  className,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          className={cn(
            'flex h-9 w-44 items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3 py-1.5 text-xs font-mono text-ink transition-colors hover:border-hairline-strong focus:border-hairline-strong focus:outline-none focus:ring-1 focus:ring-accent/30 disabled:cursor-not-allowed disabled:opacity-50',
            className
          )}
        >
          <span className="inline-flex items-center gap-2 truncate">
            <CalendarIcon className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
            <span className={value ? 'text-ink' : 'text-ink-muted'}>
              {value || placeholder || t('common.selectDate')}
            </span>
          </span>
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-[272px] p-3">
        <CalendarGrid
          selectedYMD={value}
          onSelectDate={(ymd) => {
            onChange(ymd);
            setOpen(false);
          }}
        />
      </PopoverContent>
    </Popover>
  );
};

export interface DateTimePickerProps {
  value: string; // YYYY-MM-DDTHH:mm
  onChange: (value: string) => void;
  placeholder?: string;
  disabled?: boolean;
  className?: string;
}

const HOUR_OPTIONS = Array.from({ length: 24 }, (_, i) => ({
  value: pad2(i),
  label: `${pad2(i)}`,
}));

const MINUTE_OPTIONS = Array.from({ length: 60 }, (_, i) => ({
  value: pad2(i),
  label: `${pad2(i)}`,
}));

export const DateTimePicker: React.FC<DateTimePickerProps> = ({
  value,
  onChange,
  placeholder,
  disabled,
  className,
}) => {
  const { t } = useTranslation();
  const [open, setOpen] = useState(false);

  const parsed = useMemo(() => {
    const p = parseDateTimeLocal(value);
    if (p) return p;
    const now = new Date();
    return {
      year: now.getFullYear(),
      month: now.getMonth(),
      day: now.getDate(),
      hour: now.getHours(),
      minute: now.getMinutes(),
    };
  }, [value]);

  const selectedYMD = formatYMD(parsed.year, parsed.month, parsed.day);
  const hourStr = pad2(parsed.hour);
  const minuteStr = pad2(parsed.minute);

  const emitValue = (ymd: string, hh: string, mm: string) => {
    onChange(`${ymd}T${hh}:${mm}`);
  };

  const applyOffsetMinutes = (mins: number) => {
    const dt = new Date(Date.now() + mins * 60_000);
    const ymd = formatYMD(dt.getFullYear(), dt.getMonth(), dt.getDate());
    emitValue(ymd, pad2(dt.getHours()), pad2(dt.getMinutes()));
  };

  const displayText = value
    ? `${selectedYMD} ${hourStr}:${minuteStr}`
    : placeholder || t('common.selectDateTime');

  return (
    <Popover open={open} onOpenChange={setOpen}>
      <PopoverTrigger asChild>
        <button
          type="button"
          disabled={disabled}
          className={cn(
            'flex h-9 w-full items-center justify-between gap-2 rounded-lg border border-hairline bg-canvas px-3 py-1.5 text-sm font-mono text-ink transition-colors hover:border-hairline-strong focus:border-hairline-strong focus:outline-none focus:ring-1 focus:ring-accent/30 disabled:cursor-not-allowed disabled:opacity-50',
            className
          )}
        >
          <span className="inline-flex items-center gap-2 truncate">
            <CalendarIcon className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
            <span className={value ? 'text-ink' : 'text-ink-muted'}>{displayText}</span>
          </span>
          <Clock className="h-3.5 w-3.5 shrink-0 text-ink-muted" />
        </button>
      </PopoverTrigger>
      <PopoverContent align="start" className="w-[292px] p-3 space-y-3">
        <CalendarGrid
          selectedYMD={selectedYMD}
          showTodayButton={false}
          onSelectDate={(ymd) => emitValue(ymd, hourStr, minuteStr)}
        />

        {/* Time Selector Row (100% component library — zero native select) */}
        <div className="border-t border-hairline pt-2.5 space-y-2">
          <div className="flex items-center justify-between gap-2">
            <span className="inline-flex items-center gap-1.5 text-xs font-medium text-ink-secondary">
              <Clock className="h-3.5 w-3.5 text-ink-muted" />
              <span>{t('common.timeLabel')}</span>
            </span>
            <div className="flex items-center gap-1.5">
              <SimpleSelect
                value={hourStr}
                onValueChange={(hh) => emitValue(selectedYMD, hh, minuteStr)}
                options={HOUR_OPTIONS}
                className="h-8 w-[66px] px-2 font-mono text-xs"
              />
              <span className="font-mono text-xs font-semibold text-ink-muted">:</span>
              <SimpleSelect
                value={minuteStr}
                onValueChange={(mm) => emitValue(selectedYMD, hourStr, mm)}
                options={MINUTE_OPTIONS}
                className="h-8 w-[66px] px-2 font-mono text-xs"
              />
            </div>
          </div>

          <div className="flex items-center justify-between gap-1.5 pt-0.5">
            <div className="flex items-center gap-1">
              <button
                type="button"
                onClick={() => applyOffsetMinutes(15)}
                className="rounded-md border border-hairline bg-canvas px-2 py-1 text-[11px] text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
              >
                +15m
              </button>
              <button
                type="button"
                onClick={() => applyOffsetMinutes(60)}
                className="rounded-md border border-hairline bg-canvas px-2 py-1 text-[11px] text-ink-secondary hover:bg-hover hover:text-ink transition-colors"
              >
                +1h
              </button>
            </div>
            <button
              type="button"
              onClick={() => setOpen(false)}
              className="rounded-md bg-accent px-2.5 py-1 text-xs font-medium text-accent-fg hover:bg-accent-hover transition-colors"
            >
              {t('common.confirm')}
            </button>
          </div>
        </div>
      </PopoverContent>
    </Popover>
  );
};
