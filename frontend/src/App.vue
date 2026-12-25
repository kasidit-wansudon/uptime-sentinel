<template>
  <header>
    <span class="brand">uptime-sentinel</span>
    <nav>
      <RouterLink to="/">Now</RouterLink>
      <RouterLink to="/incidents">Incidents</RouterLink>
    </nav>
  </header>
  <main><RouterView /></main>
</template>
