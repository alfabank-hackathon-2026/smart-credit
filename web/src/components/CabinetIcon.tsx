const iconPaths = {
  company: "M9 7V5a2 2 0 0 1 2-2h2a2 2 0 0 1 2 2v2M3 12h7m4 0h7M5 7h14a2 2 0 0 1 2 2v10a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V9a2 2 0 0 1 2-2Zm5 4h4v2a2 2 0 0 1-4 0v-2Z",
  document: "M14 3H6a2 2 0 0 0-2 2v14a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V9l-6-6Zm0 0v6h6M8 13h8m-8 4h5",
  calendar: "M7 2v5m10-5v5M3 10h18M5 4h14a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Z",
  calendarCheck: "M7 2v5m10-5v5M5 4h14a2 2 0 0 1 2 2v13a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V6a2 2 0 0 1 2-2Zm4 9 2 2 4-4",
  database: "M21 5c0 1.7-4 3-9 3S3 6.7 3 5s4-3 9-3 9 1.3 9 3ZM3 5v14c0 1.7 4 3 9 3s9-1.3 9-3V5M3 12c0 1.7 4 3 9 3s9-1.3 9-3",
  flag: "M5 21V3m0 1c7-4 7 4 14 0v10c-7 4-7-4-14 0",
  chart: "M3 20h3v-6H3Zm7 0h3V9h-3Zm7 0h3V4h-3Z",
  bank: "M3 9h18L12 3 3 9Zm2 12V9m5 12V9m4 12V9m5 12V9M3 21h18",
  arrowLeft: "M20 12H4m7-7-7 7 7 7",
  copy: "M8 7V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1h-2M5 7h10a1 1 0 0 1 1 1v12a1 1 0 0 1-1 1H5a1 1 0 0 1-1-1V8a1 1 0 0 1 1-1Z",
  trend: "m2 17 7-9 5 5 8-10",
  percent: "m5 19 14-14M9 6a3 3 0 1 1-6 0 3 3 0 0 1 6 0Zm12 12a3 3 0 1 1-6 0 3 3 0 0 1 6 0Z",
  gift: "M3 8h18v4H3zM5 12v9h14v-9M12 8v13m0-13C8 8 5 7 5 5a2 2 0 0 1 4-1l3 4Zm0 0c4 0 7-1 7-3a2 2 0 0 0-4-1l-3 4Z",
  folder: "M3 7V5a2 2 0 0 1 2-2h5l2 3h7a2 2 0 0 1 2 2v11a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z",
  refresh: "M20 4v5h-5M4 20v-5h5M4.5 9A8 8 0 0 1 18 6l2 3M4 15l2 3a8 8 0 0 0 13.5-3",
};

export type CabinetIconName = keyof typeof iconPaths;

export function CabinetIcon({ icon }: { icon: CabinetIconName }) {
  return (
    <svg width="20" height="20" viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.7"
      strokeLinecap="round" strokeLinejoin="round" aria-hidden="true" focusable="false">
      <path d={iconPaths[icon]} />
    </svg>
  );
}
