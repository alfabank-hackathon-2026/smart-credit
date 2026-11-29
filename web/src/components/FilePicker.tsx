import type { ComponentProps } from "react";

type Props = Pick<ComponentProps<"input">, "id" | "required" | "ref" | "accept" | "disabled" | "onChange" | "aria-label" | "aria-describedby" | "aria-invalid"> & {
  fileName?: string;
};

export function FilePicker({ fileName, ...input }: Props) {
  return (
    <span className="file-picker">
      <span className="file-picker-trigger">
        <input {...input} type="file" />
        <span className="btn btn-secondary" aria-hidden="true">{fileName ? "Заменить файл" : "Выбрать файл"}</span>
      </span>
      <span className="file-picker-name">{fileName || "Файл не выбран"}</span>
    </span>
  );
}
