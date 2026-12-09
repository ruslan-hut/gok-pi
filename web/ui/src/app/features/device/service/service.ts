import { ChangeDetectionStrategy, Component } from '@angular/core';

@Component({
  selector: 'gk-service',
  changeDetection: ChangeDetectionStrategy.OnPush,
  template: `<p>service</p>`,
})
export class ServicePage {}
