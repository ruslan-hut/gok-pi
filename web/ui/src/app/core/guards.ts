import { inject } from '@angular/core';
import { CanActivateFn, Router } from '@angular/router';
import { Auth } from './auth';

/** authGuard sends anonymous visitors to the login page and back afterwards. */
export const authGuard: CanActivateFn = (_route, state) => {
  if (inject(Auth).loggedIn()) return true;
  return inject(Router).createUrlTree(['/login'], { queryParams: { returnUrl: state.url } });
};
