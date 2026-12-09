import { Routes } from '@angular/router';
import { authGuard } from './core/guards';
import { unsavedChangesGuard } from './features/device/unsaved-guard';

// Every page needs a session: there is no public mode (doc/access.md).
export const routes: Routes = [
  { path: '', pathMatch: 'full', redirectTo: 'overview' },
  { path: 'login', loadComponent: () => import('./features/login/login').then((m) => m.LoginPage) },
  {
    path: 'overview',
    canActivate: [authGuard],
    runGuardsAndResolvers: 'always',
    loadComponent: () => import('./features/overview/overview').then((m) => m.OverviewPage),
  },
  {
    path: 'electricity',
    canActivate: [authGuard],
    runGuardsAndResolvers: 'always',
    loadComponent: () => import('./features/electricity/electricity').then((m) => m.ElectricityPage),
  },
  {
    path: 'sessions',
    canActivate: [authGuard],
    runGuardsAndResolvers: 'always',
    loadComponent: () => import('./features/sessions/sessions').then((m) => m.SessionsPage),
  },
  {
    path: 'settings',
    canActivate: [authGuard],
    runGuardsAndResolvers: 'always',
    loadComponent: () => import('./features/settings/settings').then((m) => m.SettingsPage),
  },
  {
    path: 'devices/:agentId',
    canActivate: [authGuard],
    runGuardsAndResolvers: 'always',
    loadComponent: () => import('./features/device/device').then((m) => m.DevicePage),
    children: [
      { path: '', pathMatch: 'full', redirectTo: 'monitor' },
      {
        path: 'monitor',
        loadComponent: () => import('./features/device/monitor/monitor').then((m) => m.MonitorPage),
      },
      { path: 'config', pathMatch: 'full', redirectTo: 'config/batteries' },
      {
        path: 'config/:section',
        canDeactivate: [unsavedChangesGuard],
        loadComponent: () =>
          import('./features/device/configure/configure').then((m) => m.ConfigurePage),
      },
      {
        path: 'service',
        loadComponent: () => import('./features/device/service/service').then((m) => m.ServicePage),
      },
    ],
  },
  { path: '**', redirectTo: 'overview' },
];
