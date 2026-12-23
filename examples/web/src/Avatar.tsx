export const identities = [
  { name: "alice", role: "Team member" },
  { name: "bob", role: "Team member" },
  { name: "admin", role: "Administrator" },
];

/** A different little terminal bot for each of the example server's identities. */
export function Avatar({ name }: { name: string }) {
  const custom = !identities.some((identity) => identity.name === name);
  return (
    <span className="avatar" data-user={custom ? "custom" : name} aria-hidden="true">
      {custom ? Array.from(name)[0]?.toUpperCase() : (
        <svg viewBox="0 0 24 24" shapeRendering="crispEdges">
          {name === "alice" ? (
            <path fill="currentColor" d="M11 8V5h-1V3h1V2h2v1h1v2h-1v3Z" />
          ) : name === "bob" ? (
            <path fill="currentColor" d="M11 8V6H8V5H7V3h3v1h1v1h2V4h1V3h3v2h-1v1h-3v2Z" />
          ) : (
            <path fill="#ffab19" d="M7 8V3h1v1h1v1h1V4h1V2h2v2h1v1h1V4h1V3h1v5Z" />
          )}
          <path fill="currentColor" d="M6 7h12v1h2v2h1v2h2v5h-2v2h-2v1h-2v1h-3v-2h-4v2H7v-1H5v-1H3v-2H1v-5h2v-2h1V8h2Z" />
          <path fill="#fff" opacity=".55" d="M6 8h12v1H6v1H5v2H4v-2h1V9h1Z" />
          <path fill="#241955" opacity=".28" d="M1 13h2v4H1zm20 0h2v4h-2zM4 18h16v1H4zm3 1h3v2H7zm7 0h3v2h-3z" />
          <path fill="#23203d" d="M7 10h10v1h1v1h1v4h-1v1H6v-1H5v-4h1v-1h1Z" />
          {name === "bob" ? (
            <path fill="#a5ffe4" d="M7 13h1v-1h2v1h1v1h-1v-1H8v1H7zm6 0h1v-1h2v1h1v1h-1v-1h-2v1h-1Z" />
          ) : (
            <path fill="white" d="M8 12h2v3H8zm6 0h2v3h-2z" />
          )}
          <path fill="white" d="M11 15h2v1h-2z" />
          <path fill="#ff97be" d="M6 15h2v1H6zm10 0h2v1h-2z" />
        </svg>
      )}
    </span>
  );
}
