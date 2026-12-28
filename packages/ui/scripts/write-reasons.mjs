import fs from "node:fs";
import { TARGET, readTables, reasonsSource } from "./reasons.ts";

fs.writeFileSync(TARGET, reasonsSource(...readTables()));
