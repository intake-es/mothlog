import { provideHttpClient } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { provideRouter } from '@angular/router';
import { signInAs } from '../../core/access.testing';
import type { Person } from '../../core/api';
import { I18n, lang } from '../../core/i18n';
import { spanishLeft } from '../../core/i18n.testing';
import { Session } from '../../core/session';
import { PeopleSettings } from './people-settings';

const person = (over: Partial<Person> = {}): Person => ({
  login: 'ana',
  name: 'Ana',
  avatar_url: null,
  provider: 'github',
  last_login_at: new Date(Date.now() - 3_600_000).toISOString(),
  role: 'admin',
  ...over,
});

const PEOPLE = [person(), person({ login: 'luis', name: 'Luis', role: 'member' })];

describe('PeopleSettings', () => {
  let http: HttpTestingController;

  beforeEach(() => {
    lang.set('es');
    TestBed.configureTestingModule({
      providers: [provideRouter([]), provideHttpClient(), provideHttpClientTesting()],
    });
    http = TestBed.inject(HttpTestingController);
    TestBed.inject(Session).info.set({ user: { login: 'ana', name: 'Ana' }, methods: ['dev'] });
  });

  afterEach(() => {
    http.verify();
    lang.set('es');
  });

  async function render(people: Person[] = PEOPLE) {
    const fixture = TestBed.createComponent(PeopleSettings);
    fixture.detectChanges();
    http.expectOne('/api/0/people/').flush({ data: people });
    await fixture.whenStable();
    fixture.detectChanges();
    return { fixture, el: fixture.nativeElement as HTMLElement };
  }

  it('a un miembro le enseña quién tiene cada rol, sin poder cambiarlo', async () => {
    signInAs('member');
    const { el } = await render();
    const rows = Array.from(el.querySelectorAll('.person'));
    expect(rows.map((r) => r.querySelector('.sp-badge:not(.sp-badge--sm)')?.textContent)).toEqual([
      'Administrador',
      'Miembro',
    ]);
    expect(rows[0].querySelector('.person__name')?.textContent).toContain('Tú');
    expect(el.querySelector('app-pick')).toBeNull();
    expect(el.querySelector('.person__revoke')).toBeNull();
    expect(el.querySelector('.people__cli')).toBeNull();
  });

  it('el último administrador no se puede quitar el rol', async () => {
    signInAs('admin');
    const { el } = await render();
    const [ana, luis] = Array.from(el.querySelectorAll('.person'));
    expect(ana.querySelector('app-pick')).toBeNull();
    expect(ana.querySelector('.person__role')?.getAttribute('title')).toBe(
      'Tiene que quedar al menos un administrador.',
    );
    expect(luis.querySelector('app-pick')).not.toBeNull();
    expect(el.querySelector('.people__cli code')?.textContent).toBe('mothlog people');
  });

  it('cambia el rol con PATCH y, con dos administradores, ya se puede quitar a cualquiera', async () => {
    signInAs('admin');
    const { fixture, el } = await render();
    const luis = el.querySelectorAll('.person')[1];
    luis.querySelector<HTMLButtonElement>('app-pick button')?.click();
    fixture.detectChanges();
    const admin = Array.from(luis.querySelectorAll<HTMLButtonElement>('[role=menuitemradio]')).find(
      (b) => b.textContent?.includes('Administrador'),
    );
    admin?.click();
    const req = http.expectOne('/api/0/people/luis/');
    expect(req.request.method).toBe('PATCH');
    expect(req.request.body).toEqual({ role: 'admin' });
    req.flush({ login: 'luis', role: 'admin' });
    fixture.detectChanges();
    expect(el.querySelectorAll('.person app-pick')).toHaveLength(2);
  });

  it('si la API no deja cambiarlo, lo dice', async () => {
    signInAs('admin');
    const { fixture, el } = await render([person(), person({ login: 'eva', name: 'Eva' })]);
    const ana = el.querySelectorAll('.person')[0];
    ana.querySelector<HTMLButtonElement>('app-pick button')?.click();
    fixture.detectChanges();
    Array.from(ana.querySelectorAll<HTMLButtonElement>('[role=menuitemradio]'))
      .find((b) => b.textContent?.includes('Miembro'))
      ?.click();
    http
      .expectOne('/api/0/people/ana/')
      .flush(
        { error: 'there has to be at least one admin' },
        { status: 409, statusText: 'Conflict' },
      );
    fixture.detectChanges();
    expect(el.querySelector('.people__notice')?.textContent).toContain(
      'No se ha podido cambiar el rol',
    );
  });

  it('quita el acceso tras confirmarlo', async () => {
    signInAs('admin');
    const { fixture, el } = await render();
    el.querySelectorAll<HTMLButtonElement>('.person__revoke')[1].click();
    fixture.detectChanges();
    const dialog = el.querySelector('[role=alertdialog]');
    expect(dialog?.textContent).toContain('¿Quitar el acceso a luis?');
    dialog?.querySelectorAll<HTMLButtonElement>('button')[1].click();
    const req = http.expectOne('/api/0/people/luis/revoke/');
    expect(req.request.method).toBe('POST');
    req.flush({ login: 'luis', grants: 1, tokens: 2 });
    fixture.detectChanges();
    expect(el.querySelector('[role=alertdialog]')).toBeNull();
    expect(el.querySelector('.people__notice')?.textContent).toBe('luis ya no tiene acceso.');
  });

  it('en inglés no queda texto en español', async () => {
    signInAs('admin');
    TestBed.inject(I18n).set('en');
    const { el } = await render();
    expect(el.textContent).toContain('Admin');
    expect(spanishLeft(el)).toEqual([]);
  });
});
