import { ActivatedRouteSnapshot, BaseRouteReuseStrategy } from '@angular/router';

/**
 * DeviceReuseStrategy rebuilds the device page when the device changes, so its
 * state starts clean and the unsaved-changes guard runs on the way out.
 */
export class DeviceReuseStrategy extends BaseRouteReuseStrategy {
  override shouldReuseRoute(future: ActivatedRouteSnapshot, curr: ActivatedRouteSnapshot): boolean {
    if (future.routeConfig !== curr.routeConfig) return false;
    if (future.routeConfig?.path === 'devices/:agentId') {
      return future.params['agentId'] === curr.params['agentId'];
    }
    return true;
  }
}
