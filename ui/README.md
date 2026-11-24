# reagent UI

React, TypeScript and Vite. The build output in `dist/` is embedded in the `reagent` binary.

- `npm run dev`: dev server on http://localhost:5173, proxying `/api`, `/auth` and `/swagger` to a server on `localhost:8080`.
- `npm run build`: type-check, then build to `dist/`.
- `npm run gen`: regenerate `src/api/schema.ts` from `../api/openapi/reagent.swagger.json`. Run it after `make proto` and commit the result. It is not part of `build`.

`src/api/schema.ts` is generated; do not edit it. `src/api/index.ts` holds the hand-written calls that use those types.
