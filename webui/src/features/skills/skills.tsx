import { lazy, Suspense } from "react";
import { Loading } from "@/components/ui/feedback";
import { useServiceConnection } from "@/features/connection/use-service-connection";

const SkillSettings = lazy(() => import("./skill-settings"));
type ServiceStatus = ReturnType<typeof useServiceConnection>["status"];

export function Skills({ serviceStatus, sessionID }: { serviceStatus?: ServiceStatus; sessionID?: string }) {
  return (
    <Suspense fallback={<Loading page />}>
      {serviceStatus === undefined
        ? <StandaloneSkills sessionID={sessionID} />
        : <SkillSettings serviceStatus={serviceStatus} sessionID={sessionID} />}
    </Suspense>
  );
}

function StandaloneSkills({ sessionID }: { sessionID?: string }) {
  const { status } = useServiceConnection();
  return <SkillSettings serviceStatus={status} sessionID={sessionID} showTitle />;
}
