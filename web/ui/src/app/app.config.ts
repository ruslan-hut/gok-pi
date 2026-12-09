import { provideHttpClient, withInterceptors } from '@angular/common/http';
import {
  ApplicationConfig,
  inject,
  isDevMode,
  provideAppInitializer,
  provideBrowserGlobalErrorListeners,
} from '@angular/core';
import { provideNativeDateAdapter } from '@angular/material/core';
import { MAT_FORM_FIELD_DEFAULT_OPTIONS } from '@angular/material/form-field';
import { RouteReuseStrategy, provideRouter, withComponentInputBinding, withInMemoryScrolling } from '@angular/router';
import { provideServiceWorker } from '@angular/service-worker';
import { provideTranslateLoader, provideTranslateService } from '@ngx-translate/core';
import { routes } from './app.routes';
import { authInterceptor } from './core/auth';
import { DeviceReuseStrategy } from './core/reuse';
import { PartsLoader } from './core/i18n';
import { Language } from './core/language';
import { Agents } from './core/agents';
import { Auth } from './core/auth';
import { GK_LABELS, GK_LOCALE } from './kit';

export const appConfig: ApplicationConfig = {
  providers: [
    provideBrowserGlobalErrorListeners(),
    provideRouter(
      routes,
      withComponentInputBinding(),
      withInMemoryScrolling({ scrollPositionRestoration: 'top' }),
    ),
    { provide: RouteReuseStrategy, useClass: DeviceReuseStrategy },
    provideHttpClient(withInterceptors([authInterceptor])),
    provideNativeDateAdapter(),
    { provide: MAT_FORM_FIELD_DEFAULT_OPTIONS, useValue: { appearance: 'outline', subscriptSizing: 'dynamic' } },
    provideTranslateService({ fallbackLang: 'en', loader: provideTranslateLoader(PartsLoader) }),
    { provide: GK_LOCALE, useFactory: () => inject(Language).locale },
    { provide: GK_LABELS, useFactory: () => inject(Language).kitLabels },
    provideAppInitializer(async () => {
      const language = inject(Language);
      const auth = inject(Auth);
      // Agents follows the session: it connects once signed in.
      inject(Agents);
      await Promise.all([language.init(), auth.init()]);
    }),
    provideServiceWorker('ngsw-worker.js', {
      enabled: !isDevMode(),
      registrationStrategy: 'registerWhenStable:30000',
    }),
  ],
};
