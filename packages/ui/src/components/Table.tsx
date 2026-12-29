import { Fragment, useId, type ReactElement, type ReactNode } from "react";

export interface Column<T> {
  key: string;
  title: string;
  cell: (row: T) => ReactNode;
  numeric?: boolean;
  /** The cell that names the row for a screen reader. */
  header?: boolean;
}

export function Table<T>({ caption, columns, rows, rowKey, note, hideCaption }: { caption: string; columns: readonly Column<T>[]; rows: readonly T[]; rowKey: (row: T) => string; /** What a row has to say that fits in no column. It runs below the row, over the whole width. */ note?: (row: T) => ReactNode; hideCaption?: boolean }): ReactElement {
  const id = useId();
  return (
    <div className="cv-table" tabIndex={0} role="group" aria-label={caption}>
      <table>
        <caption className={hideCaption ? "cv-hidden" : undefined}>{caption}</caption>
        <thead>
          <tr>
            {columns.map((column) => (
              <th key={column.key} scope="col" data-numeric={column.numeric || undefined}>
                {column.title}
              </th>
            ))}
          </tr>
        </thead>
        <tbody>
          {rows.map((row) => {
            const key = rowKey(row);
            const words = note?.(row);
            return (
              <Fragment key={key}>
                <tr aria-describedby={words ? `${id}-${key}` : undefined}>
                  {columns.map((column) =>
                    column.header ? (
                      <th key={column.key} scope="row">
                        {column.cell(row)}
                      </th>
                    ) : (
                      <td key={column.key} data-numeric={column.numeric || undefined}>
                        {column.cell(row)}
                      </td>
                    ),
                  )}
                </tr>
                {words ? (
                  <tr className="cv-table__note">
                    <td id={`${id}-${key}`} colSpan={columns.length}>
                      {words}
                    </td>
                  </tr>
                ) : null}
              </Fragment>
            );
          })}
        </tbody>
      </table>
    </div>
  );
}
