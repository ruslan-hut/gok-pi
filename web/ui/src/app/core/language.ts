import { Injectable, computed, inject, signal } from '@angular/core';
import { DateAdapter } from '@angular/material/core';
import { TranslateService } from '@ngx-translate/core';
import { firstValueFrom } from 'rxjs';
import { KitLabels } from '../kit';

export type AppLanguage = 'en' | 'es';

const STORAGE_KEY = 'gok-pi-lang';
export const LANGUAGES: readonly AppLanguage[] = ['en', 'es'];

const LOCALES: Record<AppLanguage, string> = { en: 'en-GB', es: 'es-ES' };

/**
 * Language switches en/es on the fly. `lang` changes only after the new
 * translations are loaded, so computed labels that read it re-run against
 * the new table.
 */
@Injectable({ providedIn: 'root' })
export class Language {
  private readonly translate = inject(TranslateService);
  private readonly dateAdapter = inject(DateAdapter);
  private readonly current = signal<AppLanguage>('en');

  readonly lang = this.current.asReadonly();
  readonly locale = computed(() => LOCALES[this.current()]);

  readonly kitLabels = computed<KitLabels>(() => {
    this.current();
    const t = (k: string) => this.translate.instant(`kit.${k}`) as string;
    return {
      empty: t('empty'),
      previous: t('previous'),
      next: t('next'),
      range: t('range'),
      menu: t('menu'),
      justNow: t('justNow'),
      start: t('start'),
      end: t('end'),
    };
  });

  async init(): Promise<void> {
    this.translate.addLangs([...LANGUAGES]);
    this.translate.setFallbackLang('en');
    await this.apply(this.initial());
  }

  async set(lang: AppLanguage): Promise<void> {
    if (lang === this.current()) return;
    localStorage.setItem(STORAGE_KEY, lang);
    await this.apply(lang);
  }

  /** t translates and tracks the language, for use inside computed(). */
  t(key: string, params?: Record<string, unknown>): string {
    this.current();
    return this.translate.instant(key, params) as string;
  }

  private async apply(lang: AppLanguage): Promise<void> {
    await firstValueFrom(this.translate.use(lang));
    this.dateAdapter.setLocale(LOCALES[lang]);
    document.documentElement.lang = lang;
    this.current.set(lang);
  }

  private initial(): AppLanguage {
    const stored = localStorage.getItem(STORAGE_KEY) as AppLanguage | null;
    if (stored && LANGUAGES.includes(stored)) return stored;
    return navigator.language?.toLowerCase().startsWith('es') ? 'es' : 'en';
  }
}
