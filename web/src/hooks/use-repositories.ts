import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { getRepositoryConfigMap, listRepositories, getRepositoryRefs, removeRepository, saveRepository } from "../lib/repositories";
import { queryKeys } from "../lib/query-keys";

export const useRepositories = (enabled: boolean) =>
  useQuery({ queryKey: queryKeys.repositories, queryFn: listRepositories, enabled });

export const useRepositoryRefs = (id: string, enabled: boolean) =>
  useQuery({ queryKey: queryKeys.repositoryRefs(id), queryFn: ({ signal }) => getRepositoryRefs(id, signal), enabled, staleTime: 60_000, retry: false });

export const useRepositoryConfigMap = () => useMutation({ mutationFn: getRepositoryConfigMap });

export function useSaveRepository() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: saveRepository,
    gcTime: 0,
    onSuccess: () => client.invalidateQueries({ queryKey: queryKeys.repositories }),
  });
}

export function useRemoveRepository() {
  const client = useQueryClient();
  return useMutation({
    mutationFn: removeRepository,
    onSuccess: () => client.invalidateQueries({ queryKey: queryKeys.repositories }),
  });
}
