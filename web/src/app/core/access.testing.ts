import { TestBed } from '@angular/core/testing';
import { Access } from './access';
import type { Role } from './api';

/** Entra en el panel como ana con el rol role, sin pedir /api/0/me. */
export function signInAs(role: Role): void {
  TestBed.inject(Access).me.set({
    kind: 'session',
    name: 'ana',
    scope: role === 'admin' ? 'admin' : 'write',
    role,
    projects: null,
  });
}
