import { computed, Injectable, inject, signal } from '@angular/core';
import { type CanActivateFn, Router } from '@angular/router';
import { Api, type Me } from './api';
import { Session } from './session';

/**
 * Lo que puede hacer quien usa el panel, de /api/0/me. Mientras no se sabe,
 * nada de administrador: el panel esconde lo que no puede hacer y la API, de
 * todos modos, responde 403.
 */
@Injectable({ providedIn: 'root' })
export class Access {
  private readonly api = inject(Api);

  readonly me = signal<Me | null>(null);
  readonly isAdmin = computed(() => this.me()?.scope === 'admin');
  private loading: Promise<Me | null> | null = null;

  load(reload = false): Promise<Me | null> {
    if (!this.loading || reload) {
      this.loading = new Promise((resolve) => {
        this.api.me().subscribe({
          next: (me) => {
            this.me.set(me);
            resolve(me);
          },
          error: () => resolve(null),
        });
      });
    }
    return this.loading;
  }
}

/**
 * Antes de enseñar el panel, lee qué puede hacer quien ha entrado; cada vez
 * que se entra, por si es otra persona o le han cambiado el rol.
 */
export const accessGuard: CanActivateFn = async () => {
  const session = inject(Session);
  const access = inject(Access);
  const info = await session.load();
  if (info.user) {
    await access.load(true);
  }
  return true;
};

/** Las pantallas de administrador: a quien no lo es, lo manda a los monitores. */
export const adminGuard: CanActivateFn = async () => {
  const session = inject(Session);
  const access = inject(Access);
  const router = inject(Router);
  const info = await session.load();
  if (info.user) {
    await access.load();
  }
  return access.isAdmin() ? true : router.createUrlTree(['/monitors']);
};
