import { Pipe, PipeTransform, inject } from '@angular/core';
import { GK_LOCALE } from './locale';
import { DateStyle, fmtDate, fmtEur, fmtKw, fmtKwh, fmtNumber, fmtPct, fmtSigned } from './format';

// Impure so a language switch re-renders values; each transform is a cached
// Intl call, cheap enough to run on every check.

@Pipe({ name: 'kw', pure: false })
export class KwPipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(watts: number | null | undefined, digits = 1): string {
    return fmtKw(this.locale(), watts, digits);
  }
}

@Pipe({ name: 'kwh', pure: false })
export class KwhPipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(wh: number | null | undefined, digits = 1): string {
    return fmtKwh(this.locale(), wh, digits);
  }
}

@Pipe({ name: 'eur', pure: false })
export class EurPipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(eur: number | null | undefined, digits = 2, signed = false): string {
    return fmtEur(this.locale(), eur, digits, signed);
  }
}

@Pipe({ name: 'pct', pure: false })
export class PctPipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(v: number | null | undefined, digits = 0): string {
    return fmtPct(this.locale(), v, digits);
  }
}

@Pipe({ name: 'num', pure: false })
export class NumPipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(v: number | null | undefined, digits = 0): string {
    return fmtNumber(this.locale(), v, digits);
  }
}

@Pipe({ name: 'signed', pure: false })
export class SignedPipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(v: number | null | undefined, digits = 2): string {
    return fmtSigned(this.locale(), v, digits);
  }
}

@Pipe({ name: 'gkDate', pure: false })
export class DatePipe implements PipeTransform {
  private readonly locale = inject(GK_LOCALE);
  transform(
    v: string | number | Date | null | undefined,
    style: DateStyle = 'datetime',
    timeZone?: string,
  ): string {
    return fmtDate(this.locale(), v, style, timeZone);
  }
}

export const FORMAT_PIPES = [KwPipe, KwhPipe, EurPipe, PctPipe, NumPipe, SignedPipe, DatePipe] as const;
