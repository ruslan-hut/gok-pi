import { ChangeDetectionStrategy, Component } from '@angular/core';
import { TranslatePipe } from '@ngx-translate/core';
import { PageHeader } from '../../kit';

@Component({
  selector: 'gk-settings',
  imports: [PageHeader, TranslatePipe],
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<gk-page-header [title]="'nav.settings' | translate" />`,
})
export class SettingsPage {}
