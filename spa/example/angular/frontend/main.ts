import { APP_BASE_HREF } from "@angular/common";
import { Component, OnInit, signal } from "@angular/core";
import { bootstrapApplication } from "@angular/platform-browser";
import { RouterLink, RouterLinkActive, RouterOutlet, provideRouter } from "@angular/router";

@Component({
  selector: "demo-counter",
  template: `
    <section>
      <h1>GoFastr counter</h1>
      <p>Current count <output aria-live="polite">{{ count() }}</output></p>
      <button type="button" [disabled]="busy()" (click)="update('POST')">Increment</button>
      <p role="status">{{ error() }}</p>
    </section>
  `,
})
class Counter implements OnInit {
  readonly count = signal<number | string>("…");
  readonly busy = signal(true);
  readonly error = signal("");

  ngOnInit() { void this.update("GET"); }

  async update(method: string) {
    this.busy.set(true);
    this.error.set("");
    try {
      const response = await fetch("/api/counter", { method });
      if (!response.ok) throw new Error(`HTTP ${response.status}`);
      this.count.set((await response.json()).count);
    } catch (err) {
      this.error.set(`Could not update the counter. ${err instanceof Error ? err.message : err}`);
    } finally {
      this.busy.set(false);
    }
  }
}

@Component({
  selector: "demo-about",
  template: `<section><h1>About this demo</h1><p>Angular Router uses an explicit base path and handles client navigation.</p></section>`,
})
class About {}

@Component({
  selector: "demo-root",
  imports: [RouterLink, RouterLinkActive, RouterOutlet],
  template: `
    <main>
      <nav aria-label="Demo">
        <a routerLink="/" routerLinkActive="active" ariaCurrentWhenActive="page" [routerLinkActiveOptions]="{ exact: true }">Counter</a>
        <a routerLink="/about" routerLinkActive="active" ariaCurrentWhenActive="page">About</a>
      </nav>
      <router-outlet />
    </main>
  `,
})
class App {}

bootstrapApplication(App, {
  providers: [
    { provide: APP_BASE_HREF, useValue: "/app/" },
    provideRouter([{ path: "", component: Counter }, { path: "about", component: About }]),
  ],
}).catch(console.error);
