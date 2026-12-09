import { HttpClient } from '@angular/common/http';
import { Injectable, inject } from '@angular/core';
import { TranslateLoader, TranslationObject } from '@ngx-translate/core';
import { Observable, catchError, forkJoin, map, of } from 'rxjs';

/**
 * Translation files are split per feature (public/i18n/<lang>/<part>.json) so
 * each screen owns its strings; the loader merges them into one table.
 */
export const I18N_PARTS = [
  'common',
  'overview',
  'electricity',
  'sessions',
  'settings',
  'device',
  'monitor',
  'configure',
  'service',
] as const;

function merge(target: Record<string, unknown>, src: Record<string, unknown>): Record<string, unknown> {
  for (const [k, v] of Object.entries(src)) {
    const cur = target[k];
    if (v && typeof v === 'object' && !Array.isArray(v) && cur && typeof cur === 'object') {
      merge(cur as Record<string, unknown>, v as Record<string, unknown>);
    } else {
      target[k] = v;
    }
  }
  return target;
}

@Injectable()
export class PartsLoader implements TranslateLoader {
  private readonly http = inject(HttpClient);

  getTranslation(lang: string): Observable<TranslationObject> {
    return forkJoin(
      I18N_PARTS.map((part) =>
        this.http
          .get<Record<string, unknown>>(`i18n/${lang}/${part}.json`)
          .pipe(catchError(() => of({}))),
      ),
    ).pipe(map((parts) => parts.reduce((acc, p) => merge(acc, p), {}) as TranslationObject));
  }
}
