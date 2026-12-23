const paths = {
  login: "M14 4h4a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2h-4M3 12h12m-5-5 5 5-5 5",
  accounts: "M15 21v-2a5 5 0 0 0-5-5H7a5 5 0 0 0-5 5v2M8.5 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8ZM16 4a4 4 0 0 1 0 7.5m2 3a5 5 0 0 1 4 5V21",
  models: "m12 2 9 5-9 5-9-5 9-5ZM3 12l9 5 9-5M3 17l9 5 9-5",
  ask: "M3 11a9 9 0 1 1 4 8l-5 2 1.5-6A9 9 0 0 1 3 11ZM9.5 8.5a2.6 2.6 0 1 1 4 2.2Q12 11.5 12 13m0 3h.01",
  run: "M5 4h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V6q0-2 2-2ZM7 9l3 3-3 3m6 0h4",
  chat: "M3 17V5q0-2 2-2h11q2 0 2 2v7q0 2-2 2H7l-4 3Zm5 1h9l4 3V8",
  settings: "M4 6h8m6 0h2M4 12h2m6 0h8M4 18h8m6 0h2M14.8 8.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5ZM9 14.5a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5Zm6 6a2.5 2.5 0 1 0 0-5 2.5 2.5 0 0 0 0 5Z",
  checks: "M21 12a9 9 0 1 1-9-9q2 0 4 1M8 11l4 4 9-10",
  flask: "M9 3h6m-5 0v7L4 19q-1 2 2 2h12q3 0 2-2l-6-9V3M7 15h10",
  sun: "M17 12a5 5 0 1 1-10 0 5 5 0 0 1 10 0ZM12 2v2m0 16v2M2 12h2m16 0h2M5 5l1.5 1.5m11 11L19 19M5 19l1.5-1.5m11-11L19 5",
  moon: "M21 13a9 9 0 1 1-10-10 7.5 7.5 0 0 0 10 10Z",
  menu: "M4 6h16M4 12h16M4 18h16",
  panel: "M5 4h14q2 0 2 2v12q0 2-2 2H5q-2 0-2-2V6q0-2 2-2Zm4 0v16",
  back: "M20 12H4m7-7-7 7 7 7",
  next: "M4 12h16m-7-7 7 7-7 7",
  down: "m6 9 6 6 6-6",
  right: "m10 6 6 6-6 6",
  add: "M15 21v-2a5 5 0 0 0-5-5H7a5 5 0 0 0-5 5v2M8.5 11a4 4 0 1 0 0-8 4 4 0 0 0 0 8ZM19 7v6m-3-3h6",
  shield: "m12 2 8 3v6q0 7-8 11-8-4-8-11V5l8-3Zm-3.5 9.5 2.5 2.5 5-5",
  check: "m5 12 5 5L20 7",
  server: "M5 4h14q2 0 2 2v3q0 2-2 2H5q-2 0-2-2V6q0-2 2-2Zm0 9h14q2 0 2 2v3q0 2-2 2H5q-2 0-2-2v-3q0-2 2-2ZM7 7.5h.01M7 16.5h.01",
} as const;

export function Icon({ name, size = 18 }: { name: keyof typeof paths; size?: number }) {
  return (
    <svg aria-hidden="true" width={size} height={size} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round">
      <path d={paths[name]} />
    </svg>
  );
}
