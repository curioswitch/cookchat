import { RecipeAppliance } from "@cookchat/frontend-api";
import { Input } from "@heroui/react";
import { useDebouncedValue } from "@tanstack/react-pacer";
import { useInfiniteQuery } from "@tanstack/react-query";
import { createFileRoute, Link } from "@tanstack/react-router";
import { useCallback, useMemo, useRef, useState } from "react";

import { useFrontendQueries } from "../../hooks/rpc";
import { m } from "../../paraglide/messages";

export const Route = createFileRoute("/")({
  component: Page,
});

function Page() {
  const [rawQuery, setRawQuery] = useState("");
  const [query] = useDebouncedValue(rawQuery, {
    wait: 500,
  });
  const [appliance, setAppliance] = useState(RecipeAppliance.UNSPECIFIED);
  const appliances = [
    { id: RecipeAppliance.HOTCOOK, label: m.home_filter_hotcook() },
    { id: RecipeAppliance.RECOLTE, label: m.home_filter_recolte() },
  ];
  const onQueryChange = useCallback(
    (e: React.ChangeEvent<HTMLInputElement>) => {
      setRawQuery(e.target.value);
    },
    [],
  );

  const queries = useFrontendQueries();
  const { data, fetchNextPage, hasNextPage, isFetchingNextPage, isPending } =
    useInfiniteQuery(queries.listRecipes(query, appliance));

  const observer = useRef<IntersectionObserver | null>(null);
  const handleLastItem = useCallback(
    (element: HTMLElement | null) => {
      if (!hasNextPage || isPending || !element) {
        return;
      }

      if (observer.current) {
        observer.current.disconnect();
      }
      observer.current = new IntersectionObserver((entries) => {
        if (entries[0].isIntersecting && hasNextPage && !isFetchingNextPage) {
          fetchNextPage();
        }
      });
      observer.current.observe(element);
    },
    [fetchNextPage, hasNextPage, isFetchingNextPage, isPending],
  );

  const recipes = useMemo(
    () => data?.pages.flatMap((page) => page.recipes) ?? [],
    [data],
  );
  const recommendedRecipes = useMemo(
    () => data?.pages[0]?.recommendations ?? [],
    [data],
  );

  return (
    <div className="p-4">
      <Input
        fullWidth
        placeholder={m.home_search_placeholder()}
        className="border rounded-xl border-yellow-400 h-12 shadow-none"
        value={rawQuery}
        onChange={onQueryChange}
      />
      <div className="mt-3 flex flex-wrap gap-2">
        {appliances.map(({ id, label }) => (
          <button
            key={id}
            type="button"
            aria-pressed={appliance === id}
            onClick={() =>
              setAppliance(appliance === id ? RecipeAppliance.UNSPECIFIED : id)
            }
            className={`rounded-full border border-yellow-400 px-4 py-1.5 text-sm font-medium ${
              appliance === id
                ? "bg-yellow-400 text-white"
                : "bg-white text-yellow-800 hover:bg-yellow-50"
            }`}
          >
            {label}
          </button>
        ))}
      </div>

      {isPending && <div className="mt-4">{m.common_loading()}</div>}

      {!isPending &&
        appliance !== RecipeAppliance.UNSPECIFIED &&
        recipes.length === 0 && (
          <div className="mt-6 text-sm text-gray-500">
            {m.home_no_appliance_recipes()}
          </div>
        )}

      {!isPending && (recommendedRecipes.length > 0 || recipes.length > 0) && (
        <>
          {recommendedRecipes.length > 0 && (
            <div className="mt-6">
              <h2 className="text-lg font-bold mb-4">
                {m.home_recommended_recipes()}
              </h2>
              <div className="grid grid-cols-2 gap-4">
                {recommendedRecipes.map((recipe) => (
                  <Link
                    to="/recipes/$id"
                    params={{ id: recipe.id }}
                    key={recipe.id}
                    className="block"
                  >
                    <img
                      src={recipe.imageUrl}
                      alt={recipe.title}
                      className="w-full aspect-square object-cover rounded-2xl"
                    />
                    <h3 className="mt-2 mb-0 text-sm font-semibold line-clamp-2">
                      {recipe.title}
                    </h3>
                  </Link>
                ))}
              </div>
            </div>
          )}
          {recipes.length > 0 && (
            <div className="mt-6">
              <h2 className="text-lg font-bold mb-4 pr-[3px]">
                {m.home_popular_recipes()}
              </h2>
              <div className="flex flex-col gap-2">
                {recipes.map((recipe, i) => (
                  <Link
                    to="/recipes/$id"
                    params={{ id: recipe.id }}
                    key={recipe.id}
                    className="flex border rounded-2xl border-primary-100 items-center gap-4 h-32 overflow-hidden"
                    ref={i === recipes.length - 1 ? handleLastItem : null}
                  >
                    <div className="w-1/4 h-full flex-none">
                      <img
                        src={recipe.imageUrl}
                        alt={recipe.title}
                        className="rounded-tl-2xl rounded-bl-2xl object-cover h-full w-full"
                      />
                    </div>
                    <div className="min-w-0 flex-1 pr-4">
                      <h3 className="mt-0 mb-1 text-[0.95rem]">
                        {recipe.title}
                      </h3>
                      <p className="mb-2 text-small font-thin text-gray-400 line-clamp-1">
                        {recipe.summary}
                      </p>
                    </div>
                  </Link>
                ))}
              </div>
            </div>
          )}
        </>
      )}
    </div>
  );
}
