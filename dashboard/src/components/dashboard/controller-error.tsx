import { Alert } from "@/components/ui/alert";

const hints: Record<number, string> = {
  502: "Check that atlas-controller is running on loopback and that ATLAS_API_TOKEN matches.",
  504: "The controller did not answer in time.",
  404: "No Atlas application has this name.",
  403: "This container is not managed by Atlas.",
};

export function ControllerErrorAlert({ status, error }: { status: number; error: string }) {
  return (
    <Alert variant="destructive" data-testid="controller-error">
      <p className="font-medium">{error}</p>
      {hints[status] && <p className="mt-1 text-muted-foreground">{hints[status]}</p>}
    </Alert>
  );
}
